// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestSnapshotPlannerIsDormant keeps the protocol-2 planner unreachable from served code. The
// previous minor's admission adds every PLANNED line to its unposted charge, including a plan's
// staged copy, so a protocol-2 row written while those pods still run would be charged twice
// there. Nothing writes one while no production code calls the planner; the slice that serves
// it must first wait out the overlap, and deleting this test is that decision.
func TestSnapshotPlannerIsDormant(t *testing.T) {
	entries, err := os.ReadDir(".")
	require.NoError(t, err)
	fset := token.NewFileSet()
	calls := map[string]map[bool][]string{
		"planFleetSnapshot":       {},
		"reviewFleetSnapshotPlan": {},
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		require.NoError(t, err)
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
				if positions, tracked := calls[sel.Sel.Name]; tracked {
					test := strings.HasSuffix(name, "_test.go")
					positions[test] = append(positions[test], fset.Position(call.Pos()).String())
				}
			}
			return true
		})
	}
	// The scanner must see the callers it is meant to see, or an empty answer proves nothing.
	for name, positions := range calls {
		require.NotEmpty(t, positions[true], "the scan found no test caller of %s", name)
		require.Empty(t, positions[false], "%s has a production caller", name)
	}
}
