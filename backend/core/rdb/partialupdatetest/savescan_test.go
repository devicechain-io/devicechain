// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package partialupdatetest

import (
	"bufio"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// The whole-row-Save guard.
//
// An exported Update* (or Rename*) method that loads a row, applies the request's
// named fields to the struct and then calls .Save(row) rewrites EVERY column from the
// stale read, so a concurrent writer's change to a field the request omitted is silently
// reverted (customers #2447, areas #2452 and notification channels were each fixed one at
// a time). Save can also insert a deleted row. Write only the named columns.
//
// This test parses every non-test source file under backend/services and backend/fleet.
// AdvancingFrom sets the clock only. Require an explicit updated_at equality on
// that chain or a listing, with a reason, in
// savescan_allowlist.txt. A listed entry that no longer offends also fails, so a fix PR
// must delete its line. It reads files outside its own module, so it is only as fresh as
// `go test -count=1` (CI passes it).
//
// Scope limit: only Save calls written directly inside the Update* or Rename* function body (closures
// included). A Save hidden in a helper the method calls is not seen.

const savescanAllowlist = "savescan_allowlist.txt"

// savescanFinding is one offending (file, function) pair.
type savescanFinding struct {
	File string // slash path relative to backend/services, or fleet/...
	Func string
	Line int
}

func (f savescanFinding) key() string { return f.File + " " + f.Func }

// scanSaveOffenders reports every exported Update* function in src that calls .Save(...)
// outside an AdvancingFrom chain with a version predicate.
func scanSaveOffenders(file, src string) ([]savescanFinding, error) {
	fset := token.NewFileSet()
	parsed, err := parser.ParseFile(fset, file, src, 0)
	if err != nil {
		return nil, err
	}
	var out []savescanFinding
	for _, d := range parsed.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Body == nil || !fn.Name.IsExported() || !isWriteMethod(fn.Name.Name) {
			continue
		}
		seen := false
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			if seen {
				return false
			}
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "Save" {
				return true
			}
			if versionGuarded(sel.X) {
				return true
			}
			seen = true
			out = append(out, savescanFinding{File: file, Func: fn.Name.Name, Line: fset.Position(call.Pos()).Line})
			return false
		})
	}
	return out, nil
}

// isWriteMethod names the exported methods this guard holds to a named-column write: an
// Update* edit and a Rename* (a token change is an edit of one column, and a whole-row Save
// there reverts or resurrects exactly as an update's does).
func isWriteMethod(name string) bool {
	return strings.HasPrefix(name, "Update") || strings.HasPrefix(name, "Rename")
}

func versionGuarded(expr ast.Expr) bool {
	var guarded bool
	for {
		call, ok := ast.Unparen(expr).(*ast.CallExpr)
		if !ok {
			return false
		}
		fun, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return false
		}
		if fun.Sel.Name == "AdvancingFrom" {
			return guarded
		}
		if fun.Sel.Name == "Where" && len(call.Args) == 2 {
			if lit, ok := call.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
				sql, _ := strconv.Unquote(lit.Value)
				guarded = guarded || sql == "updated_at = ?"
			}
		}
		expr = fun.X
	}
}

func loadSavescanAllowlist(t *testing.T) map[string]string {
	t.Helper()
	f, err := os.Open(savescanAllowlist)
	if err != nil {
		t.Fatalf("open allowlist: %v", err)
	}
	defer f.Close()
	out := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		entry, reason, found := strings.Cut(line, "#")
		fields := strings.Fields(entry)
		if len(fields) != 2 || !found || strings.TrimSpace(reason) == "" {
			t.Fatalf("allowlist line %q: want `<file> <Func> # <reason>`; a reason is mandatory", line)
		}
		out[fields[0]+" "+fields[1]] = strings.TrimSpace(reason)
	}
	return out
}

func scanSaveTrees(t *testing.T, root string) []savescanFinding {
	t.Helper()
	var found []savescanFinding
	for _, dir := range []string{"services", "fleet"} {
		count := 0
		err := filepath.WalkDir(filepath.Join(root, dir), func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return err
			}
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return err
			}
			fs, err := scanSaveOffenders(strings.TrimPrefix(filepath.ToSlash(rel), "services/"), string(b))
			found = append(found, fs...)
			count++
			return err
		})
		if err != nil || count == 0 {
			t.Fatalf("scan %s: %d sources, err=%v", dir, count, err)
		}
	}
	return found
}

func TestSaveScannerScope(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"services/example/iam", "fleet/a/b/c"} {
		path := filepath.Join(root, dir)
		if err := os.MkdirAll(path, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, file := range []string{"store.go", "store_test.go"} {
			src := []byte("package p; func UpdateOne() { db.Save(row) }")
			if err := os.WriteFile(filepath.Join(path, file), src, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	got := scanSaveTrees(t, root)
	if len(got) != 2 || got[0].File != "example/iam/store.go" || got[1].File != "fleet/a/b/c/store.go" {
		t.Fatalf("wrong scan coverage: %+v", got)
	}
}

func TestNoWholeRowSaveInUpdateMethods(t *testing.T) {
	found := scanSaveTrees(t, filepath.Join("..", "..", ".."))
	allow := loadSavescanAllowlist(t)
	hit := map[string]bool{}
	var bad []string
	for _, f := range found {
		hit[f.key()] = true
		if _, ok := allow[f.key()]; !ok {
			bad = append(bad, f.key()+" (line "+strconv.Itoa(f.Line)+")")
		}
	}
	var stale []string
	for k := range allow {
		if !hit[k] {
			stale = append(stale, k)
		}
	}
	sort.Strings(bad)
	sort.Strings(stale)
	if len(bad) > 0 {
		t.Errorf("Update* methods that Save a whole loaded row (a concurrent writer's change to an omitted field is reverted).\n"+
			"Write only the named columns (rdb.UpdateLoaded / rdb.UpdateIfUnmoved) with a race test, or,\n"+
			"for a genuine whole-object replacement, add a justified line to %s:\n  %s", savescanAllowlist, strings.Join(bad, "\n  "))
	}
	if len(stale) > 0 {
		t.Errorf("stale %s entries (no longer offending; delete them):\n  %s", savescanAllowlist, strings.Join(stale, "\n  "))
	}
}

// TestSaveScannerCatchesAPlantedOffender is the negative control: a scanner that cannot
// fail guards nothing.
func TestSaveScannerCatchesAPlantedOffender(t *testing.T) {
	const bad = `package m
func (api *Api) UpdateWidget(ctx context.Context, token string) (*W, error) {
	found, _ := api.WidgetByToken(ctx, token)
	found.Name = "x"
	result := api.RDB.DB(ctx).Omit("Foo").Save(found)
	return found, result.Error
}
func (api *Api) UpdateInTx(ctx context.Context) error {
	return api.RDB.Tx(ctx, func(tx *gorm.DB) error { return tx.Save(row).Error })
}
func UpdateClock() error { return rdb.AdvancingFrom(tx, readAt).Omit("Rules").Save(p).Error }
func UpdateUnrelated() error { return rdb.AdvancingFrom(tx, readAt).Where("id = ?", id).Save(p).Error }
func (api *Api) RenameWidget(ctx context.Context) error { row.Token = "b"; return tx.Save(row).Error }
`
	const good = `package m
func (api *Api) UpdateWidget(ctx context.Context) error {
	return api.RDB.DB(ctx).Model(row).Updates(map[string]any{"name": "x"}).Error
}
func (api *Api) UpdateGuarded(ctx context.Context) error {
	return rdb.AdvancingFrom(tx, readAt).Where("updated_at = ?", readAt).Omit("Rules").Save(p).Error
}
func (api *Api) createThing(ctx context.Context) error { return db.Save(x).Error }
func (api *Api) UpdateNested(ctx context.Context) error {
	return rdb.AdvancingFrom(tx, readAt).Where("updated_at = ?", readAt).Where("a").Omit("Rules").Save(p).Error
}
`
	got, err := scanSaveOffenders("m/x.go", bad)
	if err != nil || len(got) != 5 || got[0].Func != "UpdateWidget" || got[1].Func != "UpdateInTx" ||
		got[2].Func != "UpdateClock" || got[3].Func != "UpdateUnrelated" || got[4].Func != "RenameWidget" {
		t.Fatalf("planted offenders not caught: %+v err=%v", got, err)
	}
	if got, err := scanSaveOffenders("m/y.go", good); err != nil || len(got) != 0 {
		t.Fatalf("false positives on safe shapes: %+v err=%v", got, err)
	}
}
