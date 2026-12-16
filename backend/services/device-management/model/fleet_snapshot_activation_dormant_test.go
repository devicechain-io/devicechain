// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// snapshotActivationUses finds, in one parsed file, every way production code could wire
// snapshot activation: any reference to the constructor other than its declaration (a call,
// or the function taken as a value), and any write of the API's gate (an assignment, in any
// position of a multiple assignment, or a composite-literal field).
func snapshotActivationUses(fset *token.FileSet, file *ast.File) []string {
	var uses []string
	at := func(n ast.Node, what string) { uses = append(uses, fset.Position(n.Pos()).String()+": "+what) }
	declared := map[*ast.Ident]bool{}
	for _, decl := range file.Decls {
		if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.Name == "newFleetSnapshotActivation" {
			declared[fn.Name] = true
		}
	}
	gate := func(e ast.Expr) bool {
		switch x := e.(type) {
		case *ast.SelectorExpr:
			return x.Sel.Name == "fleetSnapshots"
		case *ast.Ident:
			return x.Name == "fleetSnapshots"
		}
		return false
	}
	ast.Inspect(file, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.Ident:
			if x.Name == "newFleetSnapshotActivation" && !declared[x] {
				at(x, "constructor reference")
			}
		case *ast.AssignStmt:
			for _, lhs := range x.Lhs {
				if gate(lhs) {
					at(lhs, "gate assignment")
				}
			}
		case *ast.KeyValueExpr:
			if gate(x.Key) {
				at(x, "gate field in a literal")
			}
		}
		return true
	})
	return uses
}

// The snapshot writer gate is allowed to import the rollout fence only while
// nothing in production constructs it (core/rolloutfence's floor-consumer
// guard names this test). A production caller makes snapshot activation
// reachable, so it must arrive together with the fence's feature guard
// coverage, and this test is the place that forces the question.
func TestSnapshotActivationHasNoProductionCaller(t *testing.T) {
	fset := token.NewFileSet()
	found := map[bool][]string{}
	err := filepath.WalkDir("..", func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") {
			return err
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		test := strings.HasSuffix(path, "_test.go")
		found[test] = append(found[test], snapshotActivationUses(fset, file)...)
		return nil
	})
	require.NoError(t, err)
	// The scanner must see the wiring the tests do, or an empty answer proves nothing.
	joined := strings.Join(found[true], "\n")
	require.Contains(t, joined, "constructor reference", "the scan found no test construction")
	require.Contains(t, joined, "gate assignment", "the scan found no test assignment of the gate")
	require.Empty(t, found[false], "snapshot activation gained a production caller; add the rollout fence's feature guard coverage first")
	require.False(t, new(Api).snapshotActivated())
}

// Each wiring shape the scanner must catch, including the ones a pattern match missed.
func TestSnapshotActivationScannerCatchesEveryWiringShape(t *testing.T) {
	for name, src := range map[string]string{
		"call":            `a, _ := newFleetSnapshotActivation(db, "i", 0, nil); _ = a`,
		"function value":  `build := newFleetSnapshotActivation; _ = build`,
		"single assign":   `api.fleetSnapshots = a`,
		"multiple assign": `x, api.fleetSnapshots = 1, a`,
		"literal field":   `_ = Api{fleetSnapshots: a}`,
	} {
		t.Run(name, func(t *testing.T) {
			fset := token.NewFileSet()
			file, err := parser.ParseFile(fset, "probe.go", "package model\nfunc probe() {\n"+src+"\n}\n", 0)
			require.NoError(t, err)
			require.Len(t, snapshotActivationUses(fset, file), 1)
		})
	}
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "decl.go", "package model\nfunc newFleetSnapshotActivation() {}\nfunc read(api *Api) bool { return api.fleetSnapshots == nil }\n", 0)
	require.NoError(t, err)
	require.Empty(t, snapshotActivationUses(fset, file), "the declaration and a read are not wiring")
}
