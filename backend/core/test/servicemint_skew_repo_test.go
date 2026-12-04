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
	"strings"
	"testing"
)

const serviceCeilingSourcePath = "backend/core/auth/service_ceiling.go"

var mintStableTag = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+$`)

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

// tags arrives in descending version order from git, on HEAD's ancestry only.
func previousMintReleaseTag(tags, headTags string) string {
	atHead := strings.Fields(headTags)
	for _, tag := range strings.Fields(tags) {
		if mintStableTag.MatchString(tag) && !slices.Contains(atHead, tag) {
			return tag
		}
	}
	return ""
}

func mintBaseline(root string) (string, string, error) {
	tag := os.Getenv("DC_BASELINE_TAG")
	if tag == "" {
		tags, err := mintGit(root, "tag", "--merged", "HEAD", "--sort=-version:refname")
		if err != nil {
			return "", "", err
		}
		headTags, err := mintGit(root, "tag", "--points-at", "HEAD")
		if err != nil {
			return "", "", err
		}
		tag = previousMintReleaseTag(string(tags), string(headTags))
		if tag == "" {
			return "", "", fmt.Errorf("no previous reachable stable release tag; fetch release history or set DC_BASELINE_TAG")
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

func TestServiceMintSkewSelectsPreviousStableRelease(t *testing.T) {
	tags := "v1.12.0-rc.1\nv1.11.0\nv1.10.2\nv1.10.0\nv1.9.0\n"
	if got := previousMintReleaseTag(tags, "v1.11.0\n"); got != "v1.10.2" {
		t.Fatalf("previous mint release = %q, want v1.10.2", got)
	}
	if got := previousMintReleaseTag("v1.12.0-rc.1\nv1.11.0\n", "v1.11.0\n"); got != "" {
		t.Fatalf("previous mint release = %q, want no baseline", got)
	}
}
