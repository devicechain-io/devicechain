// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/ledger"
)

var fleetReleaseVersion = regexp.MustCompile(`^v?([0-9]+)\.([0-9]+)\.([0-9]+)(?:[-+].*)?$`)
var fleetStableTag = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

// TestNoExecutableKindWithoutARolledFoundation is conditional: the foundation
// needs no tags. Scanning every non-test schema source conservatively includes
// migrations registered in Migrations and helpers they call; an unregistered
// enforcing migration also closes the gate. The readiness constants are excluded.
//
// The build version is DC_UPGRADE_TAG, the release/upgrade workflow's target,
// or an exact version tag on HEAD. An untagged development build has no release
// version to classify. The release workflow must supply its target through
// DC_UPGRADE_TAG (or test the tagged commit) to enforce patch refusal there.
func TestNoExecutableKindWithoutARolledFoundation(t *testing.T) {
	files, err := filepath.Glob("../schema/*.go")
	if err != nil {
		t.Fatal(err)
	}
	sources := map[string]string{}
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		sources[file] = string(data)
	}
	// An empty or misdirected glob must not read as "no enforcing migration".
	if _, ok := sources[filepath.Join("..", "schema", "baseline.go")]; !ok {
		t.Fatalf("the gate did not read the schema package (got %d files)", len(sources))
	}
	trigger := fleetEnforcementInSources(sources)
	kinds := ledger.ExecutableKinds()
	version := ""
	if len(kinds) != 0 || trigger {
		version = os.Getenv("DC_UPGRADE_TAG")
		if version == "" {
			// No exact tag is normal on a developer build. Baseline git failures
			// are independently fatal in the active gate below.
			version, _ = fleetGit("describe", "--tags", "--exact-match", "HEAD")
		}
	}
	baselineCommit := ""
	err = checkFleetOperationFoundation(kinds, trigger, strings.TrimSpace(version), func() (string, error) {
		if tag := strings.TrimSpace(os.Getenv("DC_BASELINE_TAG")); tag != "" {
			return tag, nil
		}
		// The baseline is the newest stable release BEHIND this build: a tag that points at HEAD is
		// the release under test, and it must never witness its own foundation.
		tags, err := fleetGit("tag", "--merged", "HEAD", "-l", "v[0-9]*.[0-9]*.[0-9]*")
		if err != nil {
			return "", err
		}
		self, err := fleetGit("tag", "--points-at", "HEAD")
		if err != nil {
			return "", err
		}
		return newestFleetStableTag(withoutFleetTags(tags, self)), nil
	}, func(tag string) error {
		var err error
		baselineCommit, err = fleetResolveBaseline("", tag, strings.TrimSpace(version))
		if err != nil {
			return err
		}
		_, err = fleetGit("show", baselineCommit+":backend/services/device-management/schema/migration_device_attribute_lock.go")
		return err
	}, func(string) (bool, bool, error) { return fleetBaselineActivation(baselineCommit) })
	if err != nil {
		t.Fatal(err)
	}
}

// Resolve only a stable release tag, peel it, and pin both probes to its commit.
// Releases on maintenance branches need not be ancestors of the build.
func fleetResolveBaseline(repo, tag, version string) (string, error) {
	if !fleetStableTag.MatchString(tag) {
		return "", fmt.Errorf("baseline %q is not a stable release tag", tag)
	}
	git := fleetGit
	if repo != "" {
		git = func(args ...string) (string, error) { return fleetGitIn(repo, args...) }
	}
	commit, err := git("rev-parse", "--verify", "refs/tags/"+tag+"^{commit}")
	if err != nil {
		return "", err
	}
	head, err := git("rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		return "", err
	}
	if commit == head {
		return "", errors.New("baseline tag points at HEAD")
	}
	if version == "" {
		self, err := git("tag", "--points-at", "HEAD")
		if err != nil {
			return "", err
		}
		version = newestFleetStableTag(self)
		if version == "" {
			// Untagged main builds the next minor after the highest known stable
			// release, including patch tags on divergent maintenance branches.
			tags, err := git("tag", "-l", "v[0-9]*.[0-9]*.[0-9]*")
			if err != nil {
				return "", err
			}
			latest := fleetReleaseVersion.FindStringSubmatch(newestFleetStableTag(tags))
			if latest == nil {
				return "", errors.New("cannot determine the development version line")
			}
			minor, err := strconv.Atoi(latest[2])
			if err != nil || minor == int(^uint(0)>>1) {
				return "", errors.New("cannot determine the next minor version")
			}
			version = fmt.Sprintf("v%s.%d.0", latest[1], minor+1)
		}
	}
	base, build := fleetReleaseVersion.FindStringSubmatch(tag), fleetReleaseVersion.FindStringSubmatch(version)
	if build == nil {
		return "", fmt.Errorf("cannot classify build version %q", version)
	}
	for n := 1; n <= 3; n++ {
		if base[n] != build[n] {
			if fleetVersionLess(base[n], build[n]) {
				return commit, nil
			}
			break
		}
	}
	return "", fmt.Errorf("baseline %s must be strictly older than build %s", tag, version)
}

// fleetBaselineActivation reports what activation the release at tag already carried, from the
// files directly in its device-management model and schema packages (fleetActivationEvidence).
// Any git failure, or a listing that did not reach either package, is an error: an unreadable
// baseline never reads as one that already shipped activation.
func fleetBaselineActivation(tag string) (kinds, trigger bool, err error) {
	return fleetBaselineActivationIn("", tag)
}

// fleetBaselineActivationIn is fleetBaselineActivation over the repository at repo ("" is the
// working directory's).
func fleetBaselineActivationIn(repo, tag string) (kinds, trigger bool, err error) {
	git := func(args ...string) (string, error) {
		if repo == "" {
			return fleetGit(args...)
		}
		return fleetGitIn(repo, args...)
	}
	read := func(dir string) (map[string]string, error) {
		// Not recursive: subpackages and testdata are not the package.
		listing, err := git("ls-tree", "--name-only", "--full-tree", tag, "--", dir)
		if err != nil {
			return nil, err
		}
		var names []string
		var request strings.Builder
		for _, name := range strings.Fields(listing) {
			if strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, "_test.go") {
				names = append(names, name)
				request.WriteString(tag + ":" + name + "\n")
			}
		}
		// One process for every blob: a git per file costs minutes on a slow process spawn.
		cmd := exec.Command("git", "cat-file", "--batch")
		if repo != "" {
			cmd.Dir, cmd.Env = repo, fleetRepoEnv()
		}
		cmd.Stdin = strings.NewReader(request.String())
		out, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("git cat-file at %s: %w", tag, err)
		}
		rest, sources := string(out), map[string]string{}
		for _, name := range names {
			header, body, ok := strings.Cut(rest, "\n")
			fields := strings.Fields(header)
			if !ok || len(fields) != 3 || fields[1] != "blob" {
				return nil, fmt.Errorf("git cat-file at %s: unreadable %s: %q", tag, name, header)
			}
			size, err := strconv.Atoi(fields[2])
			if err != nil || size < 0 || size+1 > len(body) || body[size] != '\n' {
				return nil, fmt.Errorf("git cat-file at %s: truncated %s", tag, name)
			}
			sources[name] = body[:size]
			rest = body[size+1:]
		}
		if rest != "" {
			return nil, fmt.Errorf("git cat-file at %s: %d unexpected trailing bytes", tag, len(rest))
		}
		return sources, nil
	}
	schema, err := read("backend/services/device-management/schema/")
	if err != nil {
		return false, false, err
	}
	if _, ok := schema["backend/services/device-management/schema/baseline.go"]; !ok {
		return false, false, fmt.Errorf("baseline %s: the probe did not read the schema package (got %d files)", tag, len(schema))
	}
	model, err := read("backend/services/device-management/model/")
	if err != nil {
		return false, false, err
	}
	if _, ok := model["backend/services/device-management/model/api.go"]; !ok {
		return false, false, fmt.Errorf("baseline %s: the probe did not read the model package (got %d files)", tag, len(model))
	}
	return fleetActivationEvidence(model, schema)
}

// fleetActivationEvidence is the baseline's proof of activation, deliberately stricter than the
// live check's conservative text scan: there a stray mention closes the gate, here it would open
// the patch exception. Only unconstrained, non-test files count, and only as parsed code:
//   - kinds: an init function that calls Register from the core ledger package;
//   - trigger: the exact installer SQL executed by the returned Migrate callback of a
//     constructor directly called by Migrations; unknown execution paths do not count.
//
// A file that does not parse is an error, never "no evidence" silently mixed with a pass.
func fleetActivationEvidence(model, schema map[string]string) (kinds, trigger bool, err error) {
	parse := func(sources map[string]string) ([]*ast.File, error) {
		var files []*ast.File
		for name, source := range sources {
			if strings.HasPrefix(filepath.Base(name), "_") || strings.HasPrefix(filepath.Base(name), ".") || strings.HasSuffix(name, "_test.go") || !strings.HasSuffix(name, ".go") {
				continue
			}
			file, err := parser.ParseFile(token.NewFileSet(), name, source, parser.ParseComments)
			if err != nil {
				return nil, fmt.Errorf("parse %s: %w", name, err)
			}
			constrained := false
			for _, group := range file.Comments {
				if group.Pos() >= file.Package {
					break
				}
				for _, c := range group.List {
					if strings.HasPrefix(c.Text, "//go:build") || strings.HasPrefix(c.Text, "// +build") {
						constrained = true
					}
				}
			}
			base := strings.TrimSuffix(filepath.Base(name), ".go")
			for _, part := range strings.Split(base, "_")[1:] {
				if fleetKnownOSArch[part] {
					constrained = true
				}
			}
			if !constrained {
				files = append(files, file)
			}
		}
		return files, nil
	}
	modelFiles, err := parse(model)
	if err != nil {
		return false, false, err
	}
	schemaFiles, err := parse(schema)
	if err != nil {
		return false, false, err
	}
	for _, file := range modelFiles {
		ledgerName := ""
		for _, spec := range file.Imports {
			if path, _ := strconv.Unquote(spec.Path.Value); path == "github.com/devicechain-io/dc-microservice/ledger" {
				ledgerName = "ledger"
				if spec.Name != nil {
					ledgerName = spec.Name.Name
				}
			}
		}
		if ledgerName == "" {
			continue
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || fn.Name.Name != "init" || fn.Body == nil {
				continue
			}
			fleetExecutedStatements(fn.Body, func(n ast.Node) {
				if call, ok := n.(*ast.CallExpr); ok {
					if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Register" {
						if id, ok := sel.X.(*ast.Ident); ok && id.Name == ledgerName {
							kinds = true
						}
					}
				}
			})
		}
	}
	installers := map[string]bool{}
	for _, file := range schemaFiles {
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || fn.Body == nil {
				continue
			}
			installers[fn.Name.Name] = fleetMigrationInstallsTrigger(fn)
		}
	}
	for _, file := range schemaFiles {
		for _, decl := range file.Decls {
			gen, ok := decl.(*ast.GenDecl)
			if !ok || gen.Tok != token.VAR {
				continue
			}
			for _, spec := range gen.Specs {
				value := spec.(*ast.ValueSpec)
				for i, name := range value.Names {
					if name.Name != "Migrations" || i >= len(value.Values) {
						continue
					}
					list, ok := value.Values[i].(*ast.CompositeLit)
					if !ok {
						continue
					}
					for _, element := range list.Elts {
						if call, ok := element.(*ast.CallExpr); ok && len(call.Args) == 0 {
							if id, ok := call.Fun.(*ast.Ident); ok && installers[id.Name] {
								trigger = true
							}
						}
					}
				}
			}
		}
	}
	return kinds, trigger, nil
}

// Only straight-line statements and the initializers of supported error guards
// prove execution. In particular, walking an expression must not enter a closure.
// Unknown control flow ends the proof; it never supplies historical evidence.
func fleetExecutedStatements(body *ast.BlockStmt, visit func(ast.Node)) {
	inspect := func(n ast.Node) {
		ast.Inspect(n, func(n ast.Node) bool {
			if _, closure := n.(*ast.FuncLit); closure {
				return false
			}
			if binary, ok := n.(*ast.BinaryExpr); ok && (binary.Op == token.LAND || binary.Op == token.LOR) {
				return false
			}
			visit(n)
			return true
		})
	}
	for _, stmt := range body.List {
		switch s := stmt.(type) {
		case *ast.AssignStmt, *ast.ExprStmt, *ast.DeclStmt:
			inspect(s)
		case *ast.ReturnStmt:
			inspect(s)
			return
		case *ast.IfStmt:
			if s.Init != nil {
				inspect(s.Init)
			}
			if !fleetMigrationGuard(s) {
				return
			}
		default:
			return
		}
	}
}

// Recognize the migrations' error-return and PostgreSQL-only guards. No branch
// body is evidence, and no arbitrary branch can make subsequent SQL reachable.
func fleetMigrationGuard(s *ast.IfStmt) bool {
	if s.Else != nil || len(s.Body.List) != 1 {
		return false
	}
	ret, ok := s.Body.List[0].(*ast.ReturnStmt)
	cond, binary := s.Cond.(*ast.BinaryExpr)
	if !ok || !binary || cond.Op != token.NEQ || len(ret.Results) != 1 {
		return false
	}
	if id, ok := cond.X.(*ast.Ident); ok && id.Name == "err" {
		right, ok := cond.Y.(*ast.Ident)
		result, same := ret.Results[0].(*ast.Ident)
		return ok && right.Name == "nil" && same && result.Name == "err" && s.Init != nil
	}
	// This is the only successful early return supported by the SQL proof.
	call, ok := cond.X.(*ast.CallExpr)
	lit, literal := cond.Y.(*ast.BasicLit)
	result, nilResult := ret.Results[0].(*ast.Ident)
	if !ok || !literal || lit.Value != `"postgres"` || !nilResult || result.Name != "nil" || s.Init != nil || len(call.Args) != 0 {
		return false
	}
	name, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || name.Sel.Name != "Name" {
		return false
	}
	dialector, ok := name.X.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	tx, ok := dialector.X.(*ast.Ident)
	return ok && dialector.Sel.Name == "Dialector" && tx.Name == "tx"
}

func fleetMigrationInstallsTrigger(fn *ast.FuncDecl) bool {
	// A supported constructor returns its own migration directly. Helpers, local
	// mutations, computed callbacks and alternate return paths are unknown.
	if len(fn.Body.List) != 1 {
		return false
	}
	ret, ok := fn.Body.List[0].(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return false
	}
	address, ok := ret.Results[0].(*ast.UnaryExpr)
	if !ok || address.Op != token.AND {
		return false
	}
	migration, ok := address.X.(*ast.CompositeLit)
	if !ok {
		return false
	}
	installed := false
	for _, element := range migration.Elts {
		field, ok := element.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		key, ok := field.Key.(*ast.Ident)
		if !ok || key.Name != "Migrate" {
			continue
		}
		callback, ok := field.Value.(*ast.FuncLit)
		if !ok || len(callback.Type.Params.List) != 1 || len(callback.Type.Params.List[0].Names) != 1 || callback.Type.Params.List[0].Names[0].Name != "tx" {
			continue
		}
		fleetExecutedStatements(callback.Body, func(n ast.Node) {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) != 1 {
				return
			}
			exec, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || exec.Sel.Name != "Exec" {
				return
			}
			tx, ok := exec.X.(*ast.Ident)
			if !ok || tx.Name != "tx" {
				return
			}
			lit, ok := call.Args[0].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return
			}
			sql, err := strconv.Unquote(lit.Value)
			if err == nil && fleetTriggerStatement(sql) {
				installed = true
			}
		})
	}
	return installed
}

// Accept the complete statement, including the exact identifier, table and
// function. The sole supported DO wrapper is the shipped re-runnable installer;
// arbitrary SQL (including comments, diagnostic strings and dead SQL branches)
// is unknown. Whitespace is immaterial in these fixed statements.
func fleetTriggerStatement(sql string) bool {
	statement := `CREATE TRIGGER dc_enforce_attr_protocol
BEFORE INSERT OR UPDATE OR DELETE ON "device-management".entity_attributes
FOR EACH ROW EXECUTE FUNCTION "device-management".dc_require_attr_protocol();`
	wrapper := `DO $dcap$ BEGIN IF NOT EXISTS (
SELECT 1 FROM pg_catalog.pg_trigger
WHERE tgname = 'dc_enforce_attr_protocol'
AND tgrelid = '"device-management".entity_attributes'::regclass
AND NOT tgisinternal ) THEN ` + statement + ` END IF; END $dcap$`
	normalize := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	return normalize(sql) == normalize(statement) || normalize(sql) == normalize(wrapper)
}

func fleetGit(args ...string) (string, error) {
	data, err := exec.Command("git", args...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %v: %w: %s", args, err, data)
	}
	return strings.TrimSpace(string(data)), nil
}

// fleetGitIn runs git in the repository at repo alone: an inherited GIT_DIR (a containerised gate
// sets one) or GIT_WORK_TREE would otherwise point it back at the working repository.
func fleetGitIn(repo string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
	cmd.Env = fleetRepoEnv()
	data, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("git %v: %w: %s", args, err, data)
	}
	return strings.TrimSpace(string(data)), nil
}

// fleetRepoEnv is the environment without any GIT_ variable.
func fleetRepoEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(kv), "GIT_") {
			env = append(env, kv)
		}
	}
	return env
}

func fleetEnforcementInSources(sources map[string]string) bool {
	for name, source := range sources {
		if strings.HasSuffix(name, "_test.go") || filepath.Base(name) == "fleet_operation_readiness_constants.go" {
			continue
		}
		if strings.Contains(source, FleetOperationEnforcementTrigger) || strings.Contains(source, FleetOperationEnforcementFunction) ||
			strings.Contains(source, "FleetOperationEnforcementTrigger") || strings.Contains(source, "FleetOperationEnforcementFunction") {
			return true
		}
	}
	return false
}

func newestFleetStableTag(output string) string {
	var tags []string
	for _, tag := range strings.Fields(output) {
		if fleetStableTag.MatchString(tag) {
			tags = append(tags, tag)
		}
	}
	sort.Slice(tags, func(i, j int) bool {
		a, b := fleetReleaseVersion.FindStringSubmatch(tags[i]), fleetReleaseVersion.FindStringSubmatch(tags[j])
		for n := 1; n <= 3; n++ {
			x, _ := strconv.Atoi(a[n])
			y, _ := strconv.Atoi(b[n])
			if x != y {
				return x < y
			}
		}
		return false
	})
	if len(tags) == 0 {
		return ""
	}
	return tags[len(tags)-1]
}

// checkFleetOperationFoundation admits activation (an executable kind, or an enforcing migration)
// only on a rolled foundation: the release the upgrade starts from must carry the device attribute
// writer protocol. Activation must also first ship in a minor, never be introduced by a patch, so a
// patch release is admitted only when its baseline already carried each part of the activation it
// carries (baselineActivation). A patch of a minor that shipped activation (a security fix to it,
// say) is not an introduction. A patch's baseline must be an earlier stable release of the SAME
// minor line, so neither an override naming the release itself (or a later one) nor a release of
// another line can vouch for it. Every unknown refuses: a malformed version (only the empty
// version of an untagged development build is exempt), an unreadable baseline, or a failed probe.
func checkFleetOperationFoundation(kinds []string, trigger bool, version string, baseline func() (string, error), witness func(string) error, baselineActivation func(string) (bool, bool, error)) error {
	if len(kinds) == 0 && !trigger {
		return nil
	}
	var v []string
	if version != "" {
		if v = fleetReleaseVersion.FindStringSubmatch(version); v == nil {
			return fmt.Errorf("fleet operation activation: cannot classify release version %q", version)
		}
	}
	patch := v != nil && v[3] != "0"
	tag, err := baseline()
	if err != nil {
		return fmt.Errorf("resolve fleet operation upgrade baseline: %w", err)
	}
	if tag == "" {
		return errors.New("fleet operation activation requires a baseline tag; fetch stable tags or set DC_BASELINE_TAG")
	}
	if err := witness(tag); err != nil {
		return fmt.Errorf("baseline %s lacks the device attribute writer protocol: %w", tag, err)
	}
	if !patch {
		return nil
	}
	b := fleetReleaseVersion.FindStringSubmatch(tag)
	if !fleetStableTag.MatchString(tag) || b == nil || b[1] != v[1] || b[2] != v[2] || !fleetVersionLess(b[3], v[3]) {
		return fmt.Errorf("fleet operation activation cannot ship in patch release %s: baseline %s is not an earlier stable release of v%s.%s", version, tag, v[1], v[2])
	}
	baseKinds, baseTrigger, err := baselineActivation(tag)
	if err != nil {
		return fmt.Errorf("fleet operation activation cannot ship in patch release %s: cannot read activation at baseline %s: %w", version, tag, err)
	}
	if (len(kinds) != 0 && !baseKinds) || (trigger && !baseTrigger) {
		return fmt.Errorf("fleet operation activation cannot ship in patch release %s: baseline %s did not carry it (executable kinds %v, enforcing migration %v)", version, tag, baseKinds, baseTrigger)
	}
	return nil
}

// fleetVersionLess compares two decimal version components numerically ("9" < "10").
func fleetVersionLess(a, b string) bool {
	x, errA := strconv.Atoi(a)
	y, errB := strconv.Atoi(b)
	return errA == nil && errB == nil && x < y
}

func TestFleetOperationFoundationSourcesAndTags(t *testing.T) {
	if fleetEnforcementInSources(map[string]string{
		"fleet_operation_readiness_constants.go": FleetOperationEnforcementFunction,
		"trigger_test.go":                        FleetOperationEnforcementTrigger,
	}) {
		t.Fatal("constants or tests activated enforcement")
	}
	for _, name := range []string{FleetOperationEnforcementTrigger, FleetOperationEnforcementFunction, "FleetOperationEnforcementTrigger", "FleetOperationEnforcementFunction"} {
		if !fleetEnforcementInSources(map[string]string{"migration_enforce.go": name}) {
			t.Fatal("enforcing migration did not activate the gate")
		}
	}
	if got := newestFleetStableTag("v1.9.2 v1.10.0 v1.11.0-rc.1 v1.8.0 nonsense"); got != "v1.10.0" {
		t.Fatalf("newest stable = %q", got)
	}
	if got := newestFleetStableTag("v1.11.0-rc.1"); got != "" {
		t.Fatalf("candidate used as baseline: %q", got)
	}
	err := checkFleetOperationFoundation([]string{"fake"}, false, "", func() (string, error) {
		return "", errors.New("git failed")
	}, func(string) error { t.Fatal("witness called after git failure"); return nil }, func(string) (bool, bool, error) {
		t.Fatal("baseline activation probed after git failure")
		return true, true, nil
	})
	if err == nil {
		t.Fatal("git failure passed activation")
	}
}

// A patch may carry activation only when its baseline already did: activation is never INTRODUCED
// by a patch, but a patch of the minor that shipped it (a security fix, say) is not refused.
func TestFleetActivationPatchRefusedOnlyWhenItIntroducesActivation(t *testing.T) {
	base := func() (string, error) { return "v1.10.0", nil }
	rolled := func(string) error { return nil }
	missing := func(string) error { return errors.New("missing") }
	carried := func(kinds, trigger bool, err error) func(string) (bool, bool, error) {
		return func(tag string) (bool, bool, error) {
			if tag != "v1.10.0" {
				t.Fatalf("probed %q, want the baseline v1.10.0", tag)
			}
			return kinds, trigger, err
		}
	}
	unprobed := func(string) (bool, bool, error) {
		t.Fatal("a non-patch build probed its baseline's activation")
		return true, true, nil
	}
	kinds := []string{"config.set"}
	for _, tc := range []struct {
		name     string
		kinds    []string
		trigger  bool
		version  string
		probe    func(string) (bool, bool, error)
		witness  func(string) error
		accepted bool
	}{
		{"patch, baseline lacks activation", kinds, true, "v1.10.1", carried(false, false, nil), rolled, false},
		{"patch candidate, baseline lacks activation", kinds, true, "v1.10.1-rc.3", carried(false, false, nil), rolled, false},
		{"patch, baseline has activation", kinds, true, "v1.10.1", carried(true, true, nil), rolled, true},
		{"patch candidate, baseline has activation", kinds, true, "v1.10.1-rc.3", carried(true, true, nil), rolled, true},
		{"patch adds kinds to a baseline with only the trigger", kinds, true, "v1.10.1", carried(false, true, nil), rolled, false},
		{"patch adds the trigger to a baseline with only kinds", kinds, true, "v1.10.1", carried(true, false, nil), rolled, false},
		{"patch with only the trigger, baseline has it", nil, true, "v1.10.2", carried(false, true, nil), rolled, true},
		{"patch, baseline probe fails", kinds, true, "v1.10.1", carried(true, true, errors.New("git failed")), rolled, false},
		{"patch, baseline has activation but no writer protocol", kinds, true, "v1.10.1", carried(true, true, nil), missing, false},
		{"minor, baseline rolled the writer protocol", kinds, true, "v1.10.0", unprobed, rolled, true},
		{"minor candidate, baseline rolled the writer protocol", kinds, true, "v1.10.0-rc.1", unprobed, rolled, true},
		{"minor, baseline lacks the writer protocol", kinds, true, "v1.10.0", unprobed, missing, false},
		{"untagged build", kinds, true, "", unprobed, rolled, true},
		{"malformed patch version", kinds, true, "v1.10.1_rc.3", unprobed, rolled, false},
		{"malformed version", kinds, true, "release-1.10", unprobed, rolled, false},
	} {
		err := checkFleetOperationFoundation(tc.kinds, tc.trigger, tc.version, base, tc.witness, tc.probe)
		if (err == nil) != tc.accepted {
			t.Errorf("%s: err = %v, want accepted=%v", tc.name, err, tc.accepted)
		}
	}
	// A patch's baseline (DC_BASELINE_TAG may name any tag) must be an earlier stable release of
	// the same minor line; the probe would say "activated" for every one of these.
	activated := func(string) (bool, bool, error) { return true, true, nil }
	for _, tc := range []struct {
		version, baseline string
		accepted          bool
	}{
		{"v1.10.1", "v1.10.0", true},
		{"v1.10.12", "v1.10.9", true},
		{"v1.10.1-rc.3", "v1.10.0", true},
		{"v1.10.1", "v1.10.1", false},      // the release under test vouching for itself
		{"v1.10.1-rc.3", "v1.10.1", false}, // ...or for its own candidate
		{"v1.10.1", "v1.10.2", false},      // a later patch
		{"v1.10.1", "v1.11.0", false},      // a later minor
		{"v1.10.1", "v2.10.0", false},      // another major
		{"v1.10.1", "v1.9.0", false},       // an earlier line cannot carry this line's activation
		{"v1.10.1", "v1.10.0-rc.2", false}, // a candidate is never a baseline
		{"v1.10.1", "HEAD", false},         // nor a revision
		{"v1.10.1", "1.10.0", false},       // nor an unprefixed name
		{"v1.10.10", "v1.10.9", true},      // numeric, not lexical
		{"v1.10.9", "v1.10.10", false},     // numeric, not lexical
	} {
		err := checkFleetOperationFoundation(kinds, true, tc.version, func() (string, error) { return tc.baseline, nil }, rolled, activated)
		if (err == nil) != tc.accepted {
			t.Errorf("patch %s on baseline %s: err = %v, want accepted=%v", tc.version, tc.baseline, err, tc.accepted)
		}
	}
	if err := checkFleetOperationFoundation(nil, false, "v1.10.1", func() (string, error) {
		t.Fatal("inert gate resolved a baseline")
		return "", nil
	}, rolled, unprobed); err != nil {
		t.Fatalf("inert gate refused: %v", err)
	}
}

// The real probe reads activation from git at a tag: v1.9.0 predates it and v1.10.0 shipped it.
// Each tag's subtest is skipped only when that tag is not fetched; an unknown tag always refuses.
func TestFleetBaselineActivationProbe(t *testing.T) {
	t.Run("unknown tag", func(t *testing.T) {
		if _, _, err := fleetBaselineActivation("v0.0.0-no-such-tag"); err == nil {
			t.Fatal("an unknown tag read as a baseline")
		}
	})
	for _, tc := range []struct {
		tag            string
		kinds, trigger bool
	}{{"v1.9.0", false, false}, {"v1.10.0", true, true}} {
		t.Run(tc.tag, func(t *testing.T) {
			if _, err := fleetGit("rev-parse", "--verify", "--quiet", tc.tag+"^{commit}"); err != nil {
				t.Skipf("tag %s not fetched", tc.tag)
			}
			kinds, trigger, err := fleetBaselineActivation(tc.tag)
			if err != nil {
				t.Fatal(err)
			}
			if kinds != tc.kinds || trigger != tc.trigger {
				t.Fatalf("kinds=%v trigger=%v, want %v %v", kinds, trigger, tc.kinds, tc.trigger)
			}
		})
	}
}

// Baseline evidence is parsed code, never a mention: anything weaker could open the patch exception.
func TestFleetActivationEvidenceIsCodeNotText(t *testing.T) {
	const ledgerImport = `import "github.com/devicechain-io/dc-microservice/ledger"` + "\n"
	register := "package model\n" + ledgerImport + "func init() { if err := ledger.Register(k); err != nil { panic(err) } }\n"
	install := fleetTestInstaller(fleetTestTriggerSQL)
	registered := "package schema\nvar (\n\tMigrations = []int{\n\t\tNewBaseline(),\n\t\tNewEnforce(),\n\t}\n)\n"
	for _, tc := range []struct {
		name           string
		model, schema  map[string]string
		kinds, trigger bool
		fails          bool
	}{
		{name: "registered kind and migration", model: map[string]string{"k.go": register}, schema: map[string]string{"e.go": install, "migrations.go": registered}, kinds: true, trigger: true},
		{name: "aliased ledger import", model: map[string]string{"k.go": "package model\nimport l \"github.com/devicechain-io/dc-microservice/ledger\"\nfunc init() { _ = l.Register(k) }\n"}, kinds: true},
		{name: "register in a comment", model: map[string]string{"k.go": "package model\n" + ledgerImport + "// ledger.Register(k)\nfunc init() { _ = ledger.Kind(nil) }\n"}},
		{name: "register in a string", model: map[string]string{"k.go": "package model\n" + ledgerImport + "var s = \"ledger.Register(k)\"\nfunc init() { _ = ledger.Kind(nil) }\n"}},
		{name: "register outside init", model: map[string]string{"k.go": "package model\n" + ledgerImport + "func registerLater() { _ = ledger.Register(k) }\n"}},
		{name: "register from another ledger", model: map[string]string{"k.go": "package model\nimport \"example.com/ledger\"\nfunc init() { _ = ledger.Register(k) }\n"}},
		{name: "register in a test file", model: map[string]string{"k_test.go": register}},
		{name: "register behind a build constraint", model: map[string]string{"k.go": "//go:build ignore\n\n" + register}},
		{name: "register in an OS-specific file", model: map[string]string{"k_windows.go": register}},
		{name: "migration not registered", schema: map[string]string{"e.go": install, "migrations.go": "package schema\nvar Migrations = []int{NewBaseline()}\n"}},
		{name: "migration registered outside Migrations", schema: map[string]string{"e.go": install, "migrations.go": "package schema\nvar Other = []int{NewEnforce()}\n"}},
		{name: "trigger named in a comment", schema: map[string]string{"e.go": "package schema\n// CREATE TRIGGER " + FleetOperationEnforcementTrigger + "\nfunc NewEnforce() int { return 0 }\n", "migrations.go": registered}},
		{name: "trigger only dropped or queried", schema: map[string]string{"e.go": "package schema\nfunc NewEnforce() int { exec(`SELECT 1 WHERE tgname = '" + FleetOperationEnforcementTrigger + "'`); return 0 }\n", "migrations.go": registered}},
		{name: "installer behind a build constraint", schema: map[string]string{"e.go": "//go:build never\n\n" + install, "migrations.go": registered}},
		{name: "unparseable file", model: map[string]string{"k.go": "package model\nfunc init( {"}, fails: true},
	} {
		kinds, trigger, err := fleetActivationEvidence(tc.model, tc.schema)
		if (err != nil) != tc.fails || kinds != tc.kinds || trigger != tc.trigger {
			t.Errorf("%s: kinds=%v trigger=%v err=%v, want %v %v fails=%v", tc.name, kinds, trigger, err, tc.kinds, tc.trigger, tc.fails)
		}
	}
}

const fleetTestTriggerSQL = `CREATE TRIGGER dc_enforce_attr_protocol
BEFORE INSERT OR UPDATE OR DELETE ON "device-management".entity_attributes
FOR EACH ROW EXECUTE FUNCTION "device-management".dc_require_attr_protocol();`

func fleetTestInstaller(sql string) string {
	return "package schema\nfunc NewEnforce() *gormigrate.Migration { return &gormigrate.Migration{Migrate: func(tx *gorm.DB) error { if err := tx.Exec(" + strconv.Quote(sql) + ").Error; err != nil { return err }; return nil }} }"
}

func TestFleetActivationRefusesAdversarialEvidence(t *testing.T) {
	register := "package model\nimport \"github.com/devicechain-io/dc-microservice/ledger\"\nfunc init() { BODY }"
	for _, body := range []string{
		"_ = func() { _ = ledger.Register(k) }",
		"if false { _ = ledger.Register(k) }",
		"return; _ = ledger.Register(k)",
		"if enabled { _ = ledger.Register(k) }",
		"_ = false && ledger.Register(k) == nil",
	} {
		t.Run(body, func(t *testing.T) {
			kinds, _, err := fleetActivationEvidence(map[string]string{"k.go": strings.ReplaceAll(register, "BODY", body)}, nil)
			if err == nil && kinds {
				t.Fatal("non-executing registration opened the patch exception")
			}
		})
	}
	registered := "package schema\nvar Migrations = []*gormigrate.Migration{NewEnforce()}"
	install := fleetTestInstaller(fleetTestTriggerSQL)
	for name, source := range map[string]string{
		"diagnostic":                "package schema\nfunc NewEnforce() *gormigrate.Migration { log.Print(" + strconv.Quote(fleetTestTriggerSQL) + "); return &gormigrate.Migration{Migrate: func(tx *gorm.DB) error { return nil }} }",
		"diagnostic in callback":    strings.ReplaceAll(install, "tx.Exec", "log.Print"),
		"different trigger":         fleetTestInstaller(strings.ReplaceAll(fleetTestTriggerSQL, "dc_enforce_attr_protocol", "dc_enforce_attr_protocol_origin")),
		"SQL diagnostic":            fleetTestInstaller("SELECT 'CREATE TRIGGER dc_enforce_attr_protocol'"),
		"SQL comment":               fleetTestInstaller("-- " + strings.ReplaceAll(fleetTestTriggerSQL, "\n", " ")),
		"uncalled callback closure": strings.ReplaceAll(install, "if err :=", "_ = func() { if err :=") + "}",
		"unreachable SQL":           strings.ReplaceAll(install, "if err :=", "return nil; if err :="),
		"conditional SQL":           strings.ReplaceAll(install, "if err :=", "if false { if err :=") + "}",
		"rollback only":             strings.ReplaceAll(install, "Migrate:", "Rollback:"),
	} {
		t.Run(name, func(t *testing.T) {
			_, trigger, err := fleetActivationEvidence(nil, map[string]string{"e.go": source, "migrations.go": registered})
			if err != nil {
				t.Fatal(err)
			}
			if trigger {
				t.Fatal("non-installing migration opened the patch exception")
			}
		})
	}
	for _, prefix := range []string{"_", "."} {
		t.Run("ignored "+prefix, func(t *testing.T) {
			kinds, trigger, err := fleetActivationEvidence(
				map[string]string{prefix + "k.go": strings.ReplaceAll(register, "BODY", "_ = ledger.Register(k)")},
				map[string]string{prefix + "e.go": install, "migrations.go": registered})
			if err != nil || kinds || trigger {
				t.Fatalf("Go-ignored files supplied evidence: %v %v %v", kinds, trigger, err)
			}
			// Ignored files must not even be parsed.
			if _, _, err := fleetActivationEvidence(map[string]string{prefix + "bad.go": "invalid Go"}, nil); err != nil {
				t.Fatal(err)
			}
		})
	}
	// Exercise the actual shipped DO wrapper, not just the direct SQL fixture.
	data, err := os.ReadFile("../schema/migration_attribute_writer_protocol.go")
	if err != nil {
		t.Fatal(err)
	}
	_, trigger, err := fleetActivationEvidence(nil, map[string]string{"e.go": string(data), "migrations.go": strings.ReplaceAll(registered, "NewEnforce", "NewAttributeWriterProtocolSchema")})
	if err != nil || !trigger {
		t.Fatalf("shipped installer refused: trigger=%v err=%v", trigger, err)
	}
}

// withoutFleetTags drops the tags in exclude from the whitespace-separated list in tags.
func withoutFleetTags(tags, exclude string) string {
	drop := map[string]bool{}
	for _, t := range strings.Fields(exclude) {
		drop[t] = true
	}
	kept := []string{}
	for _, t := range strings.Fields(tags) {
		if !drop[t] {
			kept = append(kept, t)
		}
	}
	return strings.Join(kept, " ")
}

// A release under test is never its own baseline.
func TestFleetBaselineExcludesTheReleaseUnderTest(t *testing.T) {
	if got := newestFleetStableTag(withoutFleetTags("v1.8.0 v1.9.0 v1.10.0", "v1.10.0")); got != "v1.9.0" {
		t.Fatalf("baseline = %q, want v1.9.0: the tag at HEAD must not be its own baseline", got)
	}
}

// fleetKnownOSArch is Go's list of GOOS and GOARCH values (go/build's syslist), which a file name
// suffix turns into an implicit build constraint.
var fleetKnownOSArch = func() map[string]bool {
	known := map[string]bool{}
	for _, name := range strings.Fields(`aix android darwin dragonfly freebsd hurd illumos ios js linux nacl
		netbsd openbsd plan9 solaris wasip1 windows zos 386 amd64 amd64p32 arm armbe arm64 arm64be loong64
		mips mipsle mips64 mips64le mips64p32 mips64p32le ppc ppc64 ppc64le riscv riscv64 s390 s390x sparc
		sparc64 wasm`) {
		known[name] = true
	}
	return known
}()

// The probe reads only the packages themselves, in a synthetic repository: a registration in a
// subpackage or testdata is not the baseline's model, and a tag without the packages refuses.
func TestFleetBaselineActivationReadsOnlyThePackages(t *testing.T) {
	repo := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		if _, err := fleetGitIn(repo, append([]string{"-c", "user.name=gate", "-c", "user.email=gate@example.invalid", "-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false"}, args...)...); err != nil {
			t.Fatal(err)
		}
	}
	write := func(name, source string) {
		t.Helper()
		path := filepath.Join(repo, filepath.FromSlash("backend/services/device-management/"+name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(source), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	register := "package model\nimport \"github.com/devicechain-io/dc-microservice/ledger\"\nfunc init() { _ = ledger.Register(k) }\n"
	install := fleetTestInstaller(fleetTestTriggerSQL)
	git("init", "-q")
	write("README", "x\n")
	git("add", "-A")
	git("commit", "-q", "-m", "empty")
	git("tag", "v0.9.0")
	write("schema/baseline.go", "package schema\n")
	write("schema/sub/e.go", install)
	write("schema/sub/migrations.go", "package sub\nvar Migrations = []int{NewEnforce()}\n")
	write("model/api.go", "package model\n")
	write("model/sub/k.go", register)
	write("model/testdata/k.go", register)
	git("add", "-A")
	git("commit", "-q", "-m", "nested")
	git("tag", "v1.0.0")
	write("model/k.go", register)
	write("schema/e.go", install)
	write("schema/migrations.go", "package schema\nvar Migrations = []int{NewEnforce()}\n")
	git("add", "-A")
	git("commit", "-q", "-m", "activation")
	git("tag", "v1.1.0")
	for _, tc := range []struct {
		tag            string
		kinds, trigger bool
		fails          bool
	}{{"v0.9.0", false, false, true}, {"v1.0.0", false, false, false}, {"v1.1.0", true, true, false}, {"v9.9.9", false, false, true}} {
		kinds, trigger, err := fleetBaselineActivationIn(repo, tc.tag)
		if (err != nil) != tc.fails || kinds != tc.kinds || trigger != tc.trigger {
			t.Errorf("%s: kinds=%v trigger=%v err=%v, want %v %v fails=%v", tc.tag, kinds, trigger, err, tc.kinds, tc.trigger, tc.fails)
		}
	}
	// A branch with a release-shaped name must never substitute for a missing tag.
	git("branch", "v1.0.3", "v1.0.0")
	git("update-ref", "refs/evidence/v1.0.4", "v1.0.0")
	for _, tag := range []string{"evidence", "v1.0.0-rc.1", "v1.0.0+build", "v01.0.0", "v1.00.0", "v1.0.00", "v1.2.0", "v2.0.0"} {
		git("tag", tag, "v1.0.0")
	}
	git("tag", "-a", "v1.0.1", "v1.0.0", "-m", "annotated baseline")
	head, err := fleetGitIn(repo, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	git("checkout", "-q", "-b", "side", "v1.0.0")
	git("commit", "-q", "--allow-empty", "-m", "divergent release")
	git("tag", "v1.0.2")
	git("checkout", "-q", "--detach", head)
	for _, tc := range []struct {
		tag, version string
		accepted     bool
	}{
		// lightweight and annotated
		{"v1.0.0", "v1.1.0", true}, {"v1.0.1", "v1.1.0", true},
		// branch only
		{"v1.0.3", "v1.1.0", false},
		// arbitrary ref
		{"refs/evidence/v1.0.4", "v1.1.0", false},
		// real but non-release tag
		{"evidence", "v1.1.0", false},
		{"v1.0.0-rc.1", "v1.1.0", false},
		{"v1.0.0+build", "v1.1.0", false},
		{"v01.0.0", "v1.1.0", false},
		{"v1.00.0", "v1.1.0", false},
		{"v1.0.00", "v1.1.0", false},
		// genuine tag at HEAD, even with a later target
		{"v1.1.0", "v1.2.0", false},
		// divergent maintenance release
		{"v1.0.2", "v1.1.0", true},
		// same version, different commit
		{"v1.0.2", "v1.0.2", false},
		// later patch
		{"v1.0.2", "v1.0.1", false},
		// later minor
		{"v1.2.0", "v1.1.0", false},
		// later major
		{"v2.0.0", "v1.1.0", false},
		// numeric comparison, candidate target
		{"v1.0.2", "v1.0.10-rc.1", true},
		{"v1.0.2", "invalid", false},
		// missing tag
		{"v9.9.9", "v1.1.0", false},
		// exact tag at HEAD supplies the build version
		{"v1.0.2", "", true},
	} {
		t.Run("resolve "+tc.tag+" for "+tc.version, func(t *testing.T) {
			commit, err := fleetResolveBaseline(repo, tc.tag, tc.version)
			if (err == nil) != tc.accepted {
				t.Fatalf("resolved %q: commit=%q err=%v", tc.tag, commit, err)
			}
			if tc.accepted {
				want, err := fleetGitIn(repo, "rev-parse", "refs/tags/"+tc.tag+"^{commit}")
				if err != nil || commit != want {
					t.Fatalf("not pinned to peeled commit: %q, want %q: %v", commit, want, err)
				}
			}
		})
	}
	git("tag", "-d", "v1.1.0")
	if _, err := fleetResolveBaseline(repo, "v2.0.0", ""); err != nil {
		t.Fatalf("untagged main did not infer the next minor after the highest known release: %v", err)
	}
	if _, err := fleetResolveBaseline(repo, "v1.0.2", ""); err != nil {
		t.Fatalf("untagged main refused a divergent patch baseline: %v", err)
	}
	git("checkout", "-q", "side")
	git("commit", "-q", "--allow-empty", "-m", "next patch")
	git("tag", "v1.0.3")
	if _, err := fleetResolveBaseline(repo, "v1.0.2", ""); err != nil {
		t.Fatalf("patch-tagged HEAD refused its earlier baseline: %v", err)
	}
	if _, err := fleetResolveBaseline(repo, "v1.2.0", ""); err == nil {
		t.Fatal("patch-tagged HEAD used a later known release as its baseline")
	}
}
