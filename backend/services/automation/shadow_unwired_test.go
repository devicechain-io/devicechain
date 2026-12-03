// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// 🔴 v1.11 SHIPS INTENTS AS DECLARE AND PREVIEW: NOTHING STARTS THE SHADOW RECONCILER.
//
// The reconciler's tables and claim fencing, its seam adapter and its evaluator with the two-worker
// pass (model.Reconciler, model.Evaluator, Api.AcquireIntent) are on main and ship in the binary,
// UNWIRED: the release notes say no worker writes intent_runtime or intent_plans and that shadow
// evaluation arrives in a later release. Wiring them is the IL-5 production slice, which v1.11 cut.
// A wiring that slipped into this release would start claiming and evaluating intents on every
// automation pod while the notes, the docs and the release criteria all say nothing does.
//
// The production startup path is afterMicroserviceInitialized and the lifecycle around it, but a
// wiring need not be written there (the IL-5 branch put it in a reconcile.go beside main.go), so the
// scan reads EVERY non-test Go file in this module and refuses:
//   - a call to NewReconciler, NewEvaluator or core.NewPeriodicTask (this area runs no periodic task
//     at all in v1.11, so any one is a worker this release does not describe);
//   - a Reconciler or Evaluator built as a composite literal outside its own constructor;
//   - a call to AcquireIntent anywhere but (*Reconciler).Pass, which is the only claimant.
//
// 🔴 THE v1.12 IL-5 WIRING SLICE DELETES THIS TEST, in the same change that starts the reconciler
// and rewrites the release notes that describe it as not running.

// shadowFinding names one place the scan refused.
type shadowFinding struct{ pos, what string }

// shadowWiring scans every non-test Go source under root and returns each place that builds or
// drives the SHADOW reconciler.
func shadowWiring(t *testing.T, root string) []shadowFinding {
	t.Helper()
	var found []shadowFinding
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != root && (d.Name() == "testdata" || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		for _, decl := range f.Decls {
			fn, _ := decl.(*ast.FuncDecl)
			enclosing := ""
			if fn != nil {
				enclosing = fn.Name.Name
				if fn.Recv != nil && len(fn.Recv.List) == 1 {
					enclosing = typeName(fn.Recv.List[0].Type) + "." + enclosing
				}
			}
			ast.Inspect(decl, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.CallExpr:
					switch name := calleeName(x.Fun); name {
					case "NewReconciler", "NewEvaluator", "NewPeriodicTask":
						found = append(found, shadowFinding{fset.Position(x.Pos()).String(), "calls " + name})
					case "AcquireIntent":
						if enclosing != "Reconciler.Pass" {
							found = append(found, shadowFinding{fset.Position(x.Pos()).String(), "calls AcquireIntent outside Reconciler.Pass"})
						}
					}
				case *ast.CompositeLit:
					switch name := typeName(x.Type); name {
					case "Reconciler", "Evaluator":
						if enclosing != "New"+name {
							found = append(found, shadowFinding{fset.Position(x.Pos()).String(), "builds " + name + " as a literal"})
						}
					}
				}
				return true
			})
		}
		return nil
	})
	require.NoError(t, err)
	return found
}

// calleeName is the called function's own name: f for f(...) and pkg.f(...) and x.f(...).
func calleeName(fun ast.Expr) string {
	switch f := fun.(type) {
	case *ast.Ident:
		return f.Name
	case *ast.SelectorExpr:
		return f.Sel.Name
	case *ast.IndexExpr: // a generic instantiation, f[T](...)
		return calleeName(f.X)
	}
	return ""
}

// typeName is a type expression's own name, through pointers and package qualifiers.
func typeName(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.StarExpr:
		return typeName(x.X)
	case *ast.SelectorExpr:
		return x.Sel.Name
	}
	return ""
}

func TestNoShadowReconcilerStartsInThisRelease(t *testing.T) {
	// Premise: the things the scan looks for still exist under these names. A rename would leave
	// the scan looking for nothing and passing; it must fail here instead and be re-pointed.
	model := map[string]bool{}
	fset := token.NewFileSet()
	for _, file := range []string{"model/reconciler.go", "model/evaluate.go", "model/api_tick.go"} {
		f, err := parser.ParseFile(fset, file, nil, 0)
		require.NoError(t, err)
		for _, d := range f.Decls {
			if fn, ok := d.(*ast.FuncDecl); ok {
				name := fn.Name.Name
				if fn.Recv != nil {
					name = typeName(fn.Recv.List[0].Type) + "." + name
				}
				model[name] = true
			}
		}
	}
	for _, want := range []string{"NewReconciler", "Reconciler.Pass", "NewEvaluator", "Evaluator.Evaluate", "Api.AcquireIntent"} {
		require.Truef(t, model[want], "premise: %s is no longer declared where this guard looks; re-point the guard, do not delete it", want)
	}

	found := shadowWiring(t, ".")
	var lines []string
	for _, f := range found {
		lines = append(lines, f.pos+": "+f.what)
	}
	sort.Strings(lines)
	require.Emptyf(t, lines, "the SHADOW reconciler is wired, and v1.11 ships intents as declare and preview only:\n%s",
		strings.Join(lines, "\n"))
}

// The control: the scan finds each wiring shape it exists to refuse, in a planted module laid out
// the way the IL-5 branch wired it (a reconcile.go in package main beside main.go), and stays quiet
// on a planted module whose only reconciler code is its own definition.
func TestTheShadowWiringScanSeesAWiring(t *testing.T) {
	dir := t.TempDir()
	write := func(rel, src string) {
		t.Helper()
		path := filepath.Join(dir, rel)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
		require.NoError(t, os.WriteFile(path, []byte(src), 0o600))
	}
	write("model/reconciler.go", `package model
type Reconciler struct{ API *Api }
type Evaluator struct{ API *Api }
type Api struct{}
func (api *Api) AcquireIntent() {}
func NewReconciler(api *Api) *Reconciler { return &Reconciler{API: api} }
func NewEvaluator(api *Api) *Evaluator { return &Evaluator{API: api} }
func (r *Reconciler) Pass() { r.API.AcquireIntent() }
`)
	write("model/reconciler_test.go", `package model
func helper() { _ = NewReconciler(nil); _ = &Evaluator{} }
`)
	require.Empty(t, shadowWiring(t, dir), "the definitions alone (and their tests) are not a wiring")

	write("reconcile.go", `package main
import ("example/core"; "example/model")
func startReconciler(store *model.Api) {
	r := model.NewReconciler(store, model.NewEvaluator(store, nil), nil)
	_ = core.NewPeriodicTask("automation", "intent-reconciler", 0, r.Pass)
	_ = &model.Evaluator{}
	store.AcquireIntent()
}
`)
	var whats []string
	for _, f := range shadowWiring(t, dir) {
		whats = append(whats, f.what)
	}
	sort.Strings(whats)
	require.Equal(t, []string{
		"builds Evaluator as a literal",
		"calls AcquireIntent outside Reconciler.Pass",
		"calls NewEvaluator",
		"calls NewPeriodicTask",
		"calls NewReconciler",
	}, whats)
}
