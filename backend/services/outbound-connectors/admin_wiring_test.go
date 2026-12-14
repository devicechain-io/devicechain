// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"

	"github.com/stretchr/testify/require"
)

// The admin plane (the operator's usage report) is served by the handler this service
// registers on its shared mux. The handler's own tests build a mux of their own and
// register it themselves, so they cannot see this service drop the registration.
// Running the lifecycle callback needs a whole service, so this reads what
// afterMicroserviceInitialized actually calls, as the sibling services' wiring tests do.
func TestInitializeRegistersTheAdminHandlerOnTheServiceMux(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	require.NoError(t, err)
	var args []ast.Expr
	found := false
	for _, d := range file.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Name.Name != "afterMicroserviceInitialized" {
			continue
		}
		found = true
		ast.Inspect(fd.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "RegisterAdminHandler" {
				if x, ok := sel.X.(*ast.Ident); ok && x.Name == "graphql" {
					args = call.Args
				}
			}
			return true
		})
	}
	require.True(t, found, "main.go has no afterMicroserviceInitialized")
	require.Len(t, args, 3, "initialize no longer registers the admin GraphQL handler")

	// It must be the service's own mux, API and readiness gate, not a stand-in.
	want := []string{"Microservice.Mux()", "Api", "Microservice.Readiness"}
	for i, arg := range args {
		require.Equal(t, want[i], render(arg), "RegisterAdminHandler argument %d", i)
	}
}

// render spells the small expression forms the registration is written with.
func render(e ast.Expr) string {
	switch v := e.(type) {
	case *ast.Ident:
		return v.Name
	case *ast.SelectorExpr:
		return render(v.X) + "." + v.Sel.Name
	case *ast.CallExpr:
		return render(v.Fun) + "()"
	}
	return "?"
}
