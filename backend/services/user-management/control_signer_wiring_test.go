// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"testing"

	"github.com/stretchr/testify/require"
)

// The initializer needs PostgreSQL and a broker, so its wiring is read from the source. The
// start must build the signer and check its key, must not create one, must not stop on a key
// it cannot use, and must hand that same signer to the coordinator.
func TestStartChecksTheActivationSignerAndNeverMints(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	require.NoError(t, err)
	const signer = "ControlActivationSigner"
	var built, checked, wired, enrols int
	ast.Inspect(file, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.IfStmt:
			if init, ok := n.Init.(*ast.AssignStmt); ok && types.ExprString(init.Rhs[0]) == signer+".Check(ctx)" {
				checked++
				require.Equal(t, "err != nil", types.ExprString(n.Cond))
				ast.Inspect(n.Body, func(n ast.Node) bool {
					_, stops := n.(*ast.ReturnStmt)
					require.False(t, stops, "a key that cannot be used must not stop user-management")
					return true
				})
			}
		case *ast.AssignStmt:
			if types.ExprString(n.Lhs[0]) == signer {
				require.Equal(t, "identity.NewActivationSigner(RdbManager, secretStore)", types.ExprString(n.Rhs[0]))
				built++
			}
		case *ast.CallExpr:
			name := types.ExprString(n.Fun)
			require.NotContains(t, []string{signer + ".Mint", signer + ".Rotate", signer + ".Sign"}, name, "the start must not create or use a key")
			if name == "newIAMStore().Coordinator" {
				require.Equal(t, signer, types.ExprString(n.Args[2]))
				wired++
			}
			if name == "claimreadiness.StartOwnerEnrolment" {
				require.Equal(t, signer, types.ExprString(n.Args[2]))
				enrols++
			}
		}
		return true
	})
	require.Equal(t, []int{1, 1, 1, 1}, []int{built, checked, wired, enrols}, "built, checked, wired and enrolled with once each")
}
