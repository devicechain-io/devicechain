// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package test

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

var stateLiteral = regexp.MustCompile(`^[0-9A-Z]{5}$`)

func stateOperand(expr ast.Expr) bool {
	switch x := ast.Unparen(expr).(type) {
	case *ast.SelectorExpr:
		return x.Sel.Name == "Code"
	case *ast.CallExpr:
		switch fn := x.Fun.(type) {
		case *ast.Ident:
			return fn.Name == "SQLState"
		case *ast.SelectorExpr:
			return fn.Sel.Name == "SQLState"
		}
	}
	return false
}

func stateString(expr ast.Expr) string {
	if lit, ok := ast.Unparen(expr).(*ast.BasicLit); ok && lit.Kind == token.STRING {
		value, _ := strconv.Unquote(lit.Value)
		return value
	}
	return ""
}

func rawStates(file *ast.File, report func(token.Pos, string)) {
	check := func(value ast.Expr) {
		if code := stateString(value); stateLiteral.MatchString(code) {
			report(value.Pos(), code)
		}
	}
	ast.Inspect(file, func(node ast.Node) bool {
		switch x := node.(type) {
		case *ast.BinaryExpr:
			if x.Op == token.EQL || x.Op == token.NEQ {
				if stateOperand(x.X) {
					check(x.Y)
				}
				if stateOperand(x.Y) {
					check(x.X)
				}
			}
		case *ast.SwitchStmt:
			if x.Tag != nil && stateOperand(x.Tag) {
				for _, stmt := range x.Body.List {
					for _, value := range stmt.(*ast.CaseClause).List {
						check(value)
					}
				}
			}
		case *ast.CallExpr:
			if len(x.Args) != 2 {
				break
			}
			// rolloutfence passes its literals through a local comparator.
			if id, ok := x.Fun.(*ast.Ident); ok && id.Name == "postgresCode" {
				check(x.Args[1])
			}
			fn, ok := x.Fun.(*ast.SelectorExpr)
			if !ok || fn.Sel.Name != "Contains" || !strings.HasPrefix(stateString(x.Args[1]), "UNIQUE constraint") {
				break
			}
			if call, ok := ast.Unparen(x.Args[0]).(*ast.CallExpr); ok {
				if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Error" {
					report(x.Pos(), "UNIQUE constraint")
				}
			}
		}
		return true
	})
}

// Match the exact multiset per file. Adding a comparison to a file still
// awaiting migration fails too. Remove each entry when its callers move.
func TestSQLStateVocabulary(t *testing.T) {
	remaining := map[string]string{
		"core/rolloutfence/epoch.go":               "P0F03 P0F04",
		"core/rolloutfence/epoch_postgres_test.go": "42501 P0F01 P0F01 P0F03 P0F03 P0F04 P0F04 P0F04 P0F05",
		"core/rolloutfence/owner_postgres_test.go": "40001 40001 42501 42501 42501 42501 42501 42501 P0F01 P0F02",
		"core/rolloutfence/postgres.go":            "25001 55P03 P0F01 P0F02 P0F05",
		"services/automation/model/api_intents.go": "55P03",
		// A shipped migration is a frozen snapshot and is never edited; its lock-timeout retry keeps its literal.
		"services/command-delivery/model/migration_usage_stripes.go":                 "55P03",
		"services/event-management/model/calculated_backfill.go":                     "23505",
		"services/event-management/model/migration_device_alt_id_key.go":             "40P01 55P03 57014",
		"services/event-management/model/migration_index_trim.go":                    "40P01 53200 55P03 57014",
		"services/event-management/model/migration_tenant_device_index.go":           "40P01 55P03 57014 57014 57014",
		"services/event-management/model/migration_time_leading_keys.go":             "40P01 55P03 57014 57014 57014",
		"services/event-management/model/rollup_hourly_integration_test.go":          "55P03",
		"services/event-management/model/rollup_retention_integration_test.go":       "55P03",
		"services/event-management/processor/backfill/fill.go":                       "53400",
		"services/event-management/processor/backfill/hourly.go":                     "55P03 57014",
		"services/event-management/processor/backfill/refresh.go":                    "55P03",
		"services/event-management/processor/backfill/tail.go":                       "55P03 55P03 57014",
		"services/event-management/processor/calculated_metrics_integration_test.go": "55P03",
	}
	root := filepath.Join("..", "..")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case "vendor", "node_modules", ".git", "testdata":
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if !bytes.Contains(src, []byte("Code")) && !bytes.Contains(src, []byte("SQLState")) && !bytes.Contains(src, []byte("Contains")) {
			return nil
		}
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, src, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		var found []string
		rawStates(file, func(pos token.Pos, code string) {
			if code == "UNIQUE constraint" {
				t.Errorf("%s: use conflict.Is instead of matching uniqueness text", fset.Position(pos))
				return
			}
			switch filepath.ToSlash(filepath.Dir(rel)) {
			case "core/rdb", "core/integrity", "core/conflict":
				return
			}
			found = append(found, code)
		})
		sort.Strings(found)
		if got, want := strings.Join(found, " "), remaining[rel]; got != want {
			t.Errorf("%s: raw SQLSTATEs %q, allowed %q. Use rdb predicates or remove migrated exceptions", rel, got, want)
		}
		delete(remaining, rel)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for path := range remaining {
		t.Errorf("remove stale SQLSTATE exception for %s", path)
	}
}

func TestRawStates(t *testing.T) {
	src := `package sample
func check() {
	_ = pg.Code == "55P03"
	_ = "40P01" != cause.SQLState()
	_ = rdb.SQLState(err) == "40001"
	switch pg.Code { case "23505", "53200": }
	_ = strings.Contains(err.Error(), "UNIQUE constraint failed")
	_ = result.Code == "NOT_FOUND"
	_ = strings.Contains(err.Error(), "other")
	// pg.Code == "57014"
}`
	f, err := parser.ParseFile(token.NewFileSet(), "sample.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	rawStates(f, func(_ token.Pos, code string) { got = append(got, code) })
	if strings.Join(got, " ") != "55P03 40P01 40001 23505 53200 UNIQUE constraint" {
		t.Fatalf("unexpected raw comparisons: %q", got)
	}
}
