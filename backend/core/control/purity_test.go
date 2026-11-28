// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package control

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// allowedImports is everything a non-test file of this package may import. database/sql is here
// for the NullString type alone; sqlUses holds it to that.
var allowedImports = map[string]bool{
	"database/sql": true, "errors": true, "fmt": true, "strings": true,
	"github.com/devicechain-io/dc-microservice/auth": true,
}

var sqlUses = map[string]bool{"NullString": true}

var clockCalls = map[string]bool{"Now": true, "Since": true, "Until": true, "Sleep": true, "After": true,
	"AfterFunc": true, "Tick": true, "NewTicker": true, "NewTimer": true}

// impurities lists every way one parsed file breaks the package's purity: an import outside the
// allow-list, a use of database/sql beyond its types, a clock read, or package-level mutable
// state other than an errors.New sentinel.
func impurities(fset *token.FileSet, f *ast.File) []string {
	var out []string
	for _, imp := range f.Imports {
		path, _ := strconv.Unquote(imp.Path.Value)
		if !allowedImports[path] {
			out = append(out, fmt.Sprintf("%s: imports %q; core/control is pure", fset.Position(imp.Pos()), path))
		}
	}
	ast.Inspect(f, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		x, ok := sel.X.(*ast.Ident)
		if !ok {
			return true
		}
		switch {
		case x.Name == "time" && clockCalls[sel.Sel.Name]:
			out = append(out, fmt.Sprintf("%s: time.%s reads or waits on a clock", fset.Position(sel.Pos()), sel.Sel.Name))
		case x.Name == "sql" && !sqlUses[sel.Sel.Name]:
			out = append(out, fmt.Sprintf("%s: sql.%s; database/sql is imported for NullString only", fset.Position(sel.Pos()), sel.Sel.Name))
		}
		return true
	})
	for _, decl := range f.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.VAR {
			continue
		}
		for _, spec := range gen.Specs {
			vs := spec.(*ast.ValueSpec)
			for i, name := range vs.Names {
				if i >= len(vs.Values) || !isErrorsNew(vs.Values[i]) {
					out = append(out, fmt.Sprintf("%s: package variable %s is mutable state; only errors.New sentinels may be package variables",
						fset.Position(name.Pos()), name.Name))
				}
			}
		}
	}
	return out
}

func isErrorsNew(e ast.Expr) bool {
	call, ok := e.(*ast.CallExpr)
	if !ok {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && pkg.Name == "errors" && sel.Sel.Name == "New"
}

// TestThePackageIsPure holds the package to no I/O, no clock and no mutable package state, so the
// class an effect is stamped with depends on the token and nothing else.
func TestThePackageIsPure(t *testing.T) {
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	seen := 0
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		f, err := parser.ParseFile(fset, name, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		seen++
		for _, msg := range impurities(fset, f) {
			t.Error(msg)
		}
	}
	if seen != 4 {
		t.Fatalf("checked %d source files, want 4 (class, derive, doc, stamp); a new file must be read by this guard", seen)
	}
}

// TestPurityGuardCatchesAPlantedFile is the guard's negative control: a file that breaks each
// rule once must produce one finding per rule.
func TestPurityGuardCatchesAPlantedFile(t *testing.T) {
	const planted = `package control

import (
	"database/sql"
	"errors"
	"os"
	"time"
)

var ErrOK = errors.New("a sentinel is allowed")

var override = ClassManual

func impure() {
	_ = time.Now()
	_, _ = sql.Open("pgx", "")
	_ = os.Getenv("X")
}
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "planted.go", planted, 0)
	if err != nil {
		t.Fatal(err)
	}
	got := impurities(fset, f)
	for _, want := range []string{`imports "os"`, `imports "time"`, "time.Now", "sql.Open", "package variable override"} {
		found := false
		for _, g := range got {
			if strings.Contains(g, want) {
				found = true
			}
		}
		if !found {
			t.Errorf("the guard missed %q; findings: %v", want, got)
		}
	}
	if len(got) != 5 {
		t.Errorf("%d findings, want 5 (the sentinel is allowed): %v", len(got), got)
	}
}
