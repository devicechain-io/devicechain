// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package test

import (
	"archive/tar"
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const serviceCeilingSourcePath = "backend/core/auth/service_ceiling.go"

var mintReleaseTag = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z.-]+)?$`)

type mintRelease struct {
	sites   []mintSiteRecord
	ceiling map[string][]string
}

func checkServiceMintSkew(head, old mintRelease, tag string) []string {
	problems := mintSkewProblems(head.sites, old.ceiling, "expand-before-use", "HEAD", tag)
	return append(problems, mintSkewProblems(old.sites, head.ceiling, "contract-after-stop", tag, "HEAD")...)
}

func mintSkewProblems(sites []mintSiteRecord, ceiling map[string][]string, rule, sender, receiver string) (problems []string) {
	for _, site := range sites {
		where := fmt.Sprintf("%s: %s %s:%s -> %s", rule, sender, site.File, site.Func, receiver)
		allowed, known := ceiling[site.Caller]
		if !known {
			problems = append(problems, fmt.Sprintf("%s: caller %s absent from ceiling", where, site.Caller))
			continue
		}
		for grant := range strings.SplitSeq(site.Grant, ",") {
			if grant != "" && !slices.Contains(allowed, grant) {
				problems = append(problems, fmt.Sprintf("%s: caller %s requests %s outside ceiling", where, site.Caller, grant))
			}
		}
	}
	return problems
}

func releaseMintRecords(sites []serviceMintSite) ([]mintSiteRecord, error) {
	var unresolved []string
	for _, site := range sites {
		if !site.Ledgered && site.Unresolved != "" {
			unresolved = append(unresolved, site.File+":"+site.Func+": "+site.Unresolved)
		}
	}
	if len(unresolved) != 0 {
		return nil, fmt.Errorf("unresolved mint sites:\n%s", strings.Join(unresolved, "\n"))
	}
	records := mintSiteRecords(sites)
	if len(records) == 0 {
		return nil, fmt.Errorf("no shared-secret mint sites")
	}
	return records, nil
}

func scanMintRelease(root string, ceilingSource []byte) (mintRelease, error) {
	sites, err := serviceMintSitesUnder(root, serviceMintForwarders)
	if err != nil {
		return mintRelease{}, err
	}
	records, err := releaseMintRecords(sites)
	if err != nil {
		return mintRelease{}, err
	}
	fset := token.NewFileSet()
	vocabulary, err := mintAuthorityVocabulary(fset, root)
	if err != nil {
		return mintRelease{}, err
	}
	ceiling, err := declaredMintCeiling(fset, ceilingSource, vocabulary)
	if err != nil {
		return mintRelease{}, err
	}
	return mintRelease{sites: records, ceiling: ceiling}, nil
}

func declaredMintCeiling(fset *token.FileSet, source []byte, vocabulary map[string]string) (map[string][]string, error) {
	file, err := parser.ParseFile(fset, serviceCeilingSourcePath, source, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.VAR {
			continue
		}
		for _, spec := range gen.Specs {
			value := spec.(*ast.ValueSpec)
			if len(value.Names) != 1 || value.Names[0].Name != "serviceCallers" {
				continue
			}
			if len(value.Values) != 1 {
				return nil, fmt.Errorf("serviceCallers must have a single initializer")
			}
			table, ok := value.Values[0].(*ast.CompositeLit)
			if !ok || table.Type == nil || types.ExprString(table.Type) != "map[string][]Authority" || len(table.Elts) == 0 {
				return nil, fmt.Errorf("serviceCallers must be a nonempty map[string][]Authority literal")
			}
			return mintCeilingEntries(table, vocabulary)
		}
	}
	return nil, fmt.Errorf("serviceCallers declaration is missing from %s", serviceCeilingSourcePath)
}

func mintCeilingEntries(table *ast.CompositeLit, vocabulary map[string]string) (map[string][]string, error) {
	ceiling := make(map[string][]string, len(table.Elts))
	for _, entry := range table.Elts {
		kv, ok := entry.(*ast.KeyValueExpr)
		if !ok {
			return nil, fmt.Errorf("serviceCallers entry must be key: value")
		}
		caller, literal := mintLiteral(kv.Key)
		grants, list := kv.Value.(*ast.CompositeLit)
		_, duplicate := ceiling[caller]
		if !literal || caller == "" || !list || duplicate {
			return nil, fmt.Errorf("invalid serviceCallers entry for %s", types.ExprString(kv.Key))
		}
		ceiling[caller] = nil
		for _, grant := range grants.Elts {
			name := types.ExprString(grant)
			authority, ok := vocabulary[name]
			if !ok {
				return nil, fmt.Errorf("serviceCallers[%q] has unreadable Authority %s", caller, name)
			}
			ceiling[caller] = append(ceiling[caller], authority)
		}
	}
	return ceiling, nil
}

func mintGit(root string, args ...string) ([]byte, error) {
	// Trust only the explicitly selected worktree, including when a local gate runs as another user.
	cmd := exec.Command("git", append([]string{"-c", "safe.directory=" + filepath.ToSlash(root)}, args...)...)
	cmd.Dir = root
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// mintVersion is a release tag's X.Y.Z; a prerelease suffix is reported separately.
type mintVersion [3]int

func parseMintTag(tag string) (v mintVersion, stable, ok bool) {
	m := mintReleaseTag.FindStringSubmatch(tag)
	if m == nil {
		return v, false, false
	}
	for i := range v {
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return v, false, false
		}
		v[i] = n
	}
	return v, m[4] == "", true
}

// mintBaselineTag picks the release HEAD is upgraded FROM: the old pods a rolling upgrade overlaps.
//
// HEAD CARRIES A RELEASE TAG. The baseline is hack/changelog-base.sh's rule: the highest stable
// tag semver-LOWER than HEAD's own X.Y.Z, whether or not it is reachable. A tag at HEAD (and,
// for a candidate, the stable release it is a candidate for) is never its own baseline.
//
// HEAD CARRIES NO RELEASE TAG. HEAD's version is above every release on its own line, so the
// baseline is the newest stable tag - upgrade-gate's build-path rule - except a release that
// belongs to a NEWER line than HEAD's: a patch branched from release/v1.12 after v1.13.0 shipped
// upgrades from v1.12.0, not from v1.13.0. A tag T is on a newer line exactly when HEAD holds a
// release tag of an OLDER minor than T that T does not hold (headOnly(T) is
// `git tag --merged HEAD --no-merged T`): HEAD's side of the fork carries an older release line.
// main's side of a fork never does: main holds a minor's tags only up to that minor's freeze,
// which every later release branch also holds. A tag whose commit CONTAINS HEAD (ahead, from
// `git tag --contains HEAD`) is HEAD's own future - the final of the line HEAD is a commit of - and
// is never a baseline either.
//
// WHY NOT "THE NEWEST STABLE TAG REACHABLE FROM HEAD". That was this judge's rule, and it skips
// every minor: vX.Y.0 is tagged on release/vX.Y, which main never contains, so main measured
// itself against the minor BEFORE the last one (v1.11.0 while v1.12.0 and v1.13.0 had shipped),
// a hop no operator takes - and the skew it missed is the one a real upgrade meets.
//
// No candidate is an error, never an empty answer: the caller fails loudly.
func mintBaselineTag(tags, headTags, ahead []string, headOnly func(tag string) ([]string, error)) (string, error) {
	var own *mintVersion
	for _, tag := range headTags {
		if v, _, ok := parseMintTag(tag); ok && (own == nil || slices.Compare(v[:], own[:]) > 0) {
			own = &v
		}
	}
	type candidate struct {
		tag string
		v   mintVersion
	}
	var candidates []candidate
	for _, tag := range tags {
		v, stable, ok := parseMintTag(tag)
		if !ok || !stable || slices.Contains(headTags, tag) {
			continue
		}
		if own != nil && slices.Compare(v[:], own[:]) >= 0 {
			continue
		}
		candidates = append(candidates, candidate{tag, v})
	}
	slices.SortFunc(candidates, func(a, b candidate) int { return slices.Compare(b.v[:], a.v[:]) })
	for _, c := range candidates {
		if own != nil {
			return c.tag, nil
		}
		if slices.Contains(ahead, c.tag) {
			continue
		}
		held, err := headOnly(c.tag)
		if err != nil {
			return "", err
		}
		if !slices.ContainsFunc(held, func(tag string) bool {
			v, _, ok := parseMintTag(tag)
			return ok && slices.Compare(v[:2], c.v[:2]) < 0
		}) {
			return c.tag, nil
		}
	}
	if own != nil {
		return "", fmt.Errorf("no stable release tag is lower than HEAD's own v%d.%d.%d; fetch release history or set DC_BASELINE_TAG", own[0], own[1], own[2])
	}
	return "", fmt.Errorf("no stable release tag on HEAD's release line or an older one; fetch release history or set DC_BASELINE_TAG")
}

func mintBaseline(root string) (string, string, error) {
	tag := os.Getenv("DC_BASELINE_TAG")
	if tag == "" {
		tags, err := mintGit(root, "tag", "--list")
		if err != nil {
			return "", "", err
		}
		headTags, err := mintGit(root, "tag", "--points-at", "HEAD")
		if err != nil {
			return "", "", err
		}
		ahead, err := mintGit(root, "tag", "--list", "--contains", "HEAD")
		if err != nil {
			return "", "", err
		}
		tag, err = mintBaselineTag(strings.Fields(string(tags)), strings.Fields(string(headTags)), strings.Fields(string(ahead)), func(candidate string) ([]string, error) {
			held, err := mintGit(root, "tag", "--list", "--merged", "HEAD", "--no-merged", "refs/tags/"+candidate)
			return strings.Fields(string(held)), err
		})
		if err != nil {
			return "", "", err
		}
	}
	ref := "refs/tags/" + tag
	if _, err := mintGit(root, "check-ref-format", ref); err != nil {
		return "", "", fmt.Errorf("invalid release tag %q: %w", tag, err)
	}
	baseline, err := mintGit(root, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
	if err != nil {
		return "", "", err
	}
	head, err := mintGit(root, "rev-parse", "HEAD")
	if err != nil {
		return "", "", err
	}
	if bytes.Equal(baseline, head) {
		return "", "", fmt.Errorf("baseline tag %s points at HEAD", tag)
	}
	return tag, strings.TrimSpace(string(baseline)), nil
}

func extractMintSource(archive, root string) error {
	file, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer file.Close()
	entries := tar.NewReader(file)
	for {
		header, err := entries.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		goSource := strings.HasSuffix(header.Name, ".go") && !strings.HasSuffix(header.Name, "_test.go")
		if header.Typeflag == tar.TypeDir || (!goSource && filepath.Base(header.Name) != "go.mod") {
			continue
		}
		rel, err := filepath.Localize(header.Name)
		if err != nil || !strings.HasPrefix(header.Name, "backend/") || header.Typeflag != tar.TypeReg {
			return fmt.Errorf("invalid Go source entry in release archive: %q", header.Name)
		}
		source, err := io.ReadAll(entries)
		if err != nil {
			return err
		}
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, source, 0o644); err != nil {
			return err
		}
	}
}

func TestServiceMintSkewRelease(t *testing.T) {
	if os.Getenv("DC_MINT_SKEW_CHECK") != "1" {
		t.Skip("the dedicated skew CI step runs with full release history")
	}
	root, err := filepath.Abs("../../..") // CI compiles this file list from backend/core/test.
	if err != nil {
		t.Fatal(err)
	}
	shallow, err := mintGit(root, "rev-parse", "--is-shallow-repository")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(shallow)) == "true" && os.Getenv("DC_BASELINE_TAG") == "" {
		t.Fatal("mint skew requires full release history or an explicit DC_BASELINE_TAG")
	}
	tag, commit, err := mintBaseline(root)
	if err != nil {
		t.Fatal(err)
	}
	previousRoot := t.TempDir()
	archive := filepath.Join(previousRoot, "source.tar")
	if _, err := mintGit(root, "archive", "--format=tar", "--output="+archive, commit, "backend"); err != nil {
		t.Fatalf("archive %s: %v", tag, err)
	}
	if err := extractMintSource(archive, previousRoot); err != nil {
		t.Fatalf("extract %s: %v", tag, err)
	}
	ceilingSource, err := mintGit(root, "show", commit+":"+serviceCeilingSourcePath)
	if err != nil {
		t.Fatalf("read %s ceiling: %v", tag, err)
	}
	old, err := scanMintRelease(previousRoot, ceilingSource)
	if err != nil {
		t.Fatalf("scan %s: %v", tag, err)
	}
	headSource, err := os.ReadFile(filepath.Join(root, serviceCeilingSourcePath))
	if err != nil {
		t.Fatal(err)
	}
	head, err := scanMintRelease(root, headSource)
	if err != nil {
		t.Fatalf("scan HEAD: %v", err)
	}
	t.Logf("checking HEAD (%d sites) against %s (%d sites)", len(head.sites), tag, len(old.sites))
	if problems := checkServiceMintSkew(head, old, tag); len(problems) != 0 {
		t.Fatal(strings.Join(problems, "\n"))
	}
}

func TestServiceMintSkewDirections(t *testing.T) {
	for _, tc := range []struct {
		name       string
		headGrant  string
		oldGrant   string
		headAllows []string
		oldAllows  []string
		want       string
	}{
		{"same grants", "tenant:read", "tenant:read", []string{"tenant:read"}, []string{"tenant:read"}, ""},
		{"expand ahead of use", "tenant:read", "tenant:read", []string{"tenant:read", "device:read"}, []string{"tenant:read"}, ""},
		{"stop before contracting", "tenant:read", "device:read,tenant:read", []string{"tenant:read", "device:read"}, []string{"tenant:read", "device:read"}, ""},
		{"new grant used too soon", "device:read,tenant:read", "tenant:read", []string{"tenant:read", "device:read"}, []string{"tenant:read"}, "expand-before-use"},
		{"old grant removed too soon", "tenant:read", "device:read,tenant:read", []string{"tenant:read"}, []string{"tenant:read", "device:read"}, "contract-after-stop"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const caller = "event-sources"
			head := mintRelease{
				sites:   []mintSiteRecord{{mintPair: mintPair{caller, tc.headGrant}, File: "head.go", Func: "run"}},
				ceiling: map[string][]string{caller: tc.headAllows},
			}
			old := mintRelease{
				sites:   []mintSiteRecord{{mintPair: mintPair{caller, tc.oldGrant}, File: "release.go", Func: "run"}},
				ceiling: map[string][]string{caller: tc.oldAllows},
			}
			problems := checkServiceMintSkew(head, old, "v1.11.0")
			if tc.want == "" {
				if len(problems) != 0 {
					t.Fatalf("compatible snapshots: %v", problems)
				}
				return
			}
			if len(problems) != 1 || !strings.Contains(problems[0], tc.want) ||
				!strings.Contains(problems[0], caller) || !strings.Contains(problems[0], "device:read") {
				t.Fatalf("skew problems = %v, want %s naming %s and device:read", problems, tc.want, caller)
			}
		})
	}
}

func TestServiceMintSkewRejectsIncompleteScan(t *testing.T) {
	for _, tc := range []struct {
		name  string
		sites []serviceMintSite
		want  string
	}{
		{"empty", nil, "no shared-secret mint sites"},
		{"unresolved", []serviceMintSite{
			{Caller: "event-sources", File: "source.go", Kind: "direct", Authorities: []string{"tenant:read"}},
			{File: "broken.go", Func: "run", Unresolved: "unreadable authorities"},
		}, "broken.go:run: unreadable authorities"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := releaseMintRecords(tc.sites)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("releaseMintRecords error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestServiceMintSkewKeepsAttributedSites(t *testing.T) {
	sites := []serviceMintSite{
		{File: "lifecycle_resolver.go", Func: "NewTenantLifecycleGatesFor", Ledgered: true, Unresolved: "non-literal subject"},
		{File: "source.go", Func: "wire", Kind: "forwarder", Caller: "event-sources", Authorities: []string{"tenant:read"}},
	}
	records, err := releaseMintRecords(sites)
	if err != nil || len(records) != 1 || records[0].Caller != "event-sources" {
		t.Fatalf("releaseMintRecords = %v, %v, want only the attributed event-sources mint", records, err)
	}
}

// plantMintHistory builds the release shape this repository has, in a throwaway repository: a
// minor is frozen on main, and its candidates and final are tagged on a release branch main
// never contains. Tags named in omit are not planted (a release that has not shipped yet).
//
//	main:          c0 (v1.11.0-rc.1, v1.11.0) - f12 - f13 (v1.13.0-rc.1) - tip
//	release/v1.12: f12 - (v1.12.0-rc.1) - (v1.12.0) - fix
//	release/v1.13: f13 - (v1.13.0-rc.2) - [pre-final] - (v1.13.0)
func plantMintHistory(t *testing.T, omit ...string) string {
	t.Helper()
	root := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=planted", "GIT_AUTHOR_EMAIL=planted@example.invalid",
			"GIT_COMMITTER_NAME=planted", "GIT_COMMITTER_EMAIL=planted@example.invalid")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v: %s", strings.Join(args, " "), err, out)
		}
	}
	commit := func(name string, tags ...string) {
		t.Helper()
		git("commit", "-q", "--allow-empty", "--no-verify", "-m", name)
		for _, tag := range tags {
			if !slices.Contains(omit, tag) {
				git("tag", tag)
			}
		}
	}
	git("init", "-q", "-b", "main")
	commit("c0", "v1.11.0-rc.1", "v1.11.0")
	commit("f12")
	git("branch", "release/v1.12")
	commit("f13", "v1.13.0-rc.1")
	git("branch", "release/v1.13")
	commit("tip")
	git("checkout", "-q", "release/v1.12")
	commit("r12a", "v1.12.0-rc.1")
	commit("r12b", "v1.12.0")
	commit("r12c")
	git("checkout", "-q", "release/v1.13")
	commit("r13a", "v1.13.0-rc.2")
	commit("r13b")
	git("branch", "pre-final")
	commit("r13c", "v1.13.0")
	return root
}

// reachableMintRule is the rule this judge used to apply: the newest stable tag reachable from
// HEAD that does not point at HEAD. Kept here only as the control the table measures against.
func reachableMintRule(t *testing.T, root string) string {
	t.Helper()
	tags, err := mintGit(root, "tag", "--merged", "HEAD", "--sort=-version:refname")
	if err != nil {
		t.Fatal(err)
	}
	return newestStableMintTag(t, root, strings.Fields(string(tags)))
}

// newestStableMintRule is the build-path rule of upgrade-gate and hack/fleet-baseline-tag.sh: the
// newest stable tag in the repository that does not point at HEAD, with no regard to HEAD's line.
func newestStableMintRule(t *testing.T, root string) string {
	t.Helper()
	tags, err := mintGit(root, "tag", "--list", "--sort=-version:refname")
	if err != nil {
		t.Fatal(err)
	}
	return newestStableMintTag(t, root, strings.Fields(string(tags)))
}

func newestStableMintTag(t *testing.T, root string, sorted []string) string {
	t.Helper()
	atHead, err := mintGit(root, "tag", "--points-at", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	for _, tag := range sorted {
		if _, stable, ok := parseMintTag(tag); ok && stable && !slices.Contains(strings.Fields(string(atHead)), tag) {
			return tag
		}
	}
	return ""
}

func TestServiceMintSkewBaselineSelection(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Fatal("the baseline selection is judged against planted git history; git is required")
	}
	t.Setenv("DC_BASELINE_TAG", "")
	falsified := map[string]bool{}
	cases := []struct {
		name     string
		omit     []string
		at       string
		override string
		want     string // "" = selection must fail
		reach    string // what the old reachable rule answers
		newest   string // what the newest-stable rule answers
	}{
		{name: "main after the newest minor shipped", at: "main",
			want: "v1.13.0", reach: "v1.11.0", newest: "v1.13.0"},
		{name: "main while the next minor is in candidates", omit: []string{"v1.13.0"}, at: "main",
			want: "v1.12.0", reach: "v1.11.0", newest: "v1.12.0"},
		{name: "release branch before its final", omit: []string{"v1.13.0"}, at: "pre-final",
			want: "v1.12.0", reach: "v1.11.0", newest: "v1.12.0"},
		{name: "a commit behind its line's final", at: "pre-final",
			want: "v1.12.0", reach: "v1.11.0", newest: "v1.13.0"},
		{name: "a final tag at HEAD is not its own baseline", at: "v1.13.0",
			want: "v1.12.0", reach: "v1.11.0", newest: "v1.12.0"},
		{name: "a candidate re-run after its final shipped", at: "v1.13.0-rc.2",
			want: "v1.12.0", reach: "v1.11.0", newest: "v1.13.0"},
		{name: "an older release branch after a newer minor shipped", at: "release/v1.12",
			want: "v1.12.0", reach: "v1.12.0", newest: "v1.13.0"},
		{name: "an older release's final at HEAD", at: "v1.12.0",
			want: "v1.11.0", reach: "v1.11.0", newest: "v1.13.0"},
		{name: "the first release has no baseline", at: "v1.11.0",
			want: "", reach: "", newest: "v1.13.0"},
		{name: "no stable release at all", omit: []string{"v1.11.0", "v1.12.0", "v1.13.0"}, at: "main",
			want: "", reach: "", newest: ""},
		{name: "DC_BASELINE_TAG overrides", at: "main", override: "v1.12.0",
			want: "v1.12.0", reach: "v1.11.0", newest: "v1.13.0"},
		{name: "DC_BASELINE_TAG at HEAD is refused", at: "v1.13.0", override: "v1.13.0",
			want: "", reach: "v1.11.0", newest: "v1.12.0"},
	}
	// Planted on the parent test, so a repository outlives the case that first needs it.
	repos := map[string]string{}
	for _, tc := range cases {
		if key := strings.Join(tc.omit, ","); repos[key] == "" {
			repos[key] = plantMintHistory(t, tc.omit...)
		}
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := repos[strings.Join(tc.omit, ",")]
			if _, err := mintGit(root, "checkout", "-q", "--detach", tc.at); err != nil {
				t.Fatal(err)
			}
			if tc.override != "" {
				t.Setenv("DC_BASELINE_TAG", tc.override)
			}
			got, commit, err := mintBaseline(root)
			switch {
			case tc.want == "" && err == nil:
				t.Fatalf("baseline at %s = %s, want a loud failure", tc.at, got)
			case tc.want != "" && err != nil:
				t.Fatalf("baseline at %s: %v, want %s", tc.at, err, tc.want)
			case got != tc.want:
				t.Fatalf("baseline at %s = %s, want %s", tc.at, got, tc.want)
			case tc.want != "" && commit == "":
				t.Fatalf("baseline %s resolved to no commit", got)
			}
			if tc.override != "" {
				return // the controls below judge selection, which an override bypasses
			}
			if r := reachableMintRule(t, root); r != tc.reach {
				t.Fatalf("reachable control at %s = %q, want %q", tc.at, r, tc.reach)
			} else if r != tc.want {
				falsified["reachable"] = true
			}
			if n := newestStableMintRule(t, root); n != tc.newest {
				t.Fatalf("newest-stable control at %s = %q, want %q", tc.at, n, tc.newest)
			} else if n != tc.want {
				falsified["newest"] = true
			}
		})
	}
	// Each simpler rule must lose at least one case, or the table cannot tell this rule from it.
	for _, rule := range []string{"reachable", "newest"} {
		if !falsified[rule] {
			t.Errorf("no case separates the selection from the %s rule", rule)
		}
	}
}
