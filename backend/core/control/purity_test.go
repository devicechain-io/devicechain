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
// for the NullString type alone; sqlUses holds it to that. time is allowed only
// for Time and Duration, the caller-supplied instants and intervals.
var allowedImports = map[string]bool{
	"database/sql": true, "errors": true, "fmt": true, "strings": true, "time": true,
	"github.com/devicechain-io/dc-microservice/auth": true,
}

var sqlUses = map[string]bool{"NullString": true}

// fmtUses is the part of fmt the package needs: building an error. fmt is also the package that
// writes to stdout and to any io.Writer, so every other name (Println, Fprintf, ...) is refused.
var fmtUses = map[string]bool{"Errorf": true}

// impurities lists every way one parsed file breaks the package's purity: an import outside the
// allow-list, a use of database/sql beyond its types, a use of fmt beyond Errorf, a clock read, or package-level mutable
// state other than an errors.New sentinel.
func impurities(fset *token.FileSet, f *ast.File) []string {
	var out []string
	// local maps the name each import is used under in this file to its path, so a selector is
	// judged by the package it names, not by the identifier spelling: `db "database/sql"` makes
	// db.Open a database/sql call. A dot import would make sql's (or time's) functions callable
	// with no selector at all, out of this check's sight, so it is refused outright; a blank
	// import binds no name.
	local := map[string]string{}
	for _, imp := range f.Imports {
		path, _ := strconv.Unquote(imp.Path.Value)
		if !allowedImports[path] {
			out = append(out, fmt.Sprintf("%s: imports %q; core/control is pure", fset.Position(imp.Pos()), path))
		}
		name := path[strings.LastIndex(path, "/")+1:]
		if imp.Name != nil {
			name = imp.Name.Name
		}
		switch name {
		case ".":
			out = append(out, fmt.Sprintf("%s: dot import of %q; its uses would carry no selector this guard can judge", fset.Position(imp.Pos()), path))
		case "_":
		default:
			local[name] = path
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
		switch path := local[x.Name]; {
		case path == "time" && sel.Sel.Name != "Time" && sel.Sel.Name != "Duration":
			out = append(out, fmt.Sprintf("%s: %s.%s (time.%s); time is imported for Time and Duration only", fset.Position(sel.Pos()), x.Name, sel.Sel.Name, sel.Sel.Name))
		case path == "fmt" && !fmtUses[sel.Sel.Name]:
			out = append(out, fmt.Sprintf("%s: %s.%s (fmt.%s); fmt is imported for Errorf only", fset.Position(sel.Pos()), x.Name, sel.Sel.Name, sel.Sel.Name))
		case path == "database/sql" && !sqlUses[sel.Sel.Name]:
			out = append(out, fmt.Sprintf("%s: %s.%s (sql.%s); database/sql is imported for NullString only", fset.Position(sel.Pos()), x.Name, sel.Sel.Name, sel.Sel.Name))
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
	if seen != 12 {
		t.Fatalf("checked %d source files, want 12 (activation, admit, class, decision, derive, doc, enforced, enforced_dormant, floor, interlock, point, stamp); a new file must be read by this guard", seen)
	}
}

// TestPurityGuardCatchesAPlantedFile is the guard's negative control: a file that breaks each
// rule once must produce one finding per rule.
func TestPurityGuardCatchesAPlantedFile(t *testing.T) {
	const planted = `package control

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"time"
)

var ErrOK = errors.New("a sentinel is allowed")

var override = ClassManual

func impure() {
	_ = time.Now()
	_, _ = sql.Open("pgx", "")
	_ = os.Getenv("X")
	fmt.Println("I/O through an allowed import")
	_ = fmt.Errorf("Errorf is allowed")
}
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "planted.go", planted, 0)
	if err != nil {
		t.Fatal(err)
	}
	got := impurities(fset, f)
	for _, want := range []string{`imports "os"`, "time.Now", "sql.Open", "fmt.Println", "package variable override"} {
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
		t.Errorf("%d findings, want 5 (the sentinel and time types are allowed): %v", len(got), got)
	}
}

// TestPurityGuardResolvesImportNames is the second negative control: the rules follow the package
// a selector names, not the identifier it is spelled with. An aliased database/sql or time is
// still caught, a dot import is refused, and an unrelated identifier spelled "sql" or "time" is
// not a finding.
func TestPurityGuardResolvesImportNames(t *testing.T) {
	const planted = `package control

import (
	db "database/sql"
	clock "time"
	. "strings"
	_ "errors"
	out "fmt"
)

type local struct{ Open func() }

func aliased() {
	_ = clock.Now()
	_, _ = db.Open("pgx", "")
	var _ db.NullString
	sql := local{}
	sql.Open()
	_ = ToUpper("x")
	out.Println("aliased fmt")
	_ = out.Errorf("allowed")
}
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "aliased.go", planted, 0)
	if err != nil {
		t.Fatal(err)
	}
	got := impurities(fset, f)
	for _, want := range []string{"clock.Now (time.Now)", "db.Open (sql.Open)", "out.Println (fmt.Println)", `dot import of "strings"`} {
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
	if len(got) != 4 {
		t.Errorf("%d findings, want 4 (db.NullString and a local named sql are allowed): %v", len(got), got)
	}
}
