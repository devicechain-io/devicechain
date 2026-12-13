// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"testing"

	"github.com/stretchr/testify/require"
)

// The default suite has no Postgres for the full initializer. Pin the production
// opt-in here. TestDelegatedAlarmAckRolloutOverHTTP exercises both authority fields
// with eligible memberships and the manager switch on and off.
func TestInitializerEnablesDelegatedAlarmAckOnlyOnExplicitOptIn(t *testing.T) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "main.go", nil, 0)
	require.NoError(t, err)

	var wiring []string
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "afterMicroserviceInitialized" {
			continue
		}
		ast.Inspect(fn.Body, func(node ast.Node) bool {
			switch n := node.(type) {
			case *ast.AssignStmt:
				name, ok := n.Lhs[0].(*ast.Ident)
				if !ok || name.Name != "delegatedAlarmAck" {
					return true
				}
			case *ast.CallExpr:
				method, ok := n.Fun.(*ast.SelectorExpr)
				if !ok || method.Sel.Name != "SetDelegatedAlarmAck" {
					return true
				}
			default:
				return true
			}
			var setting bytes.Buffer
			require.NoError(t, format.Node(&setting, fset, node))
			wiring = append(wiring, setting.String())
			return false
		})
	}
	require.Equal(t, []string{
		`delegatedAlarmAck := os.Getenv(identity.DelegatedAlarmAckEnableEnv) == "true"`,
		"IdentityManager.SetDelegatedAlarmAck(delegatedAlarmAck)",
		"AdminService.SetDelegatedAlarmAck(delegatedAlarmAck)",
	}, wiring)
}
