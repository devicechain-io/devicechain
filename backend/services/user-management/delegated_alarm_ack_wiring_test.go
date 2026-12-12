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

	var settings []string
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "afterMicroserviceInitialized" {
			continue
		}
		ast.Inspect(fn.Body, func(node ast.Node) bool {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				return true
			}
			method, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || method.Sel.Name != "SetDelegatedAlarmAck" {
				return true
			}
			receiver, ok := method.X.(*ast.Ident)
			require.True(t, ok && receiver.Name == "IdentityManager")
			require.Len(t, call.Args, 1)
			var setting bytes.Buffer
			require.NoError(t, format.Node(&setting, fset, call.Args[0]))
			settings = append(settings, setting.String())
			return false
		})
	}
	require.Equal(t, []string{`os.Getenv(identity.DelegatedAlarmAckEnableEnv) == "true"`}, settings)
}
