// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package releasebaseline

import (
	"go/ast"
	"go/parser"
	"go/token"
	"testing"
)

func TestFleetFoundationUsesTheSharedBaselineSelector(t *testing.T) {
	// On a dormant foundation the gate never selects a baseline. Check the
	// resolver passed by its real entry point even on that release line.
	source := "../../../../backend/services/device-management/model/fleet_operation_gate_test.go"
	file, err := parser.ParseFile(token.NewFileSet(), source, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, decl := range file.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "TestNoExecutableKindWithoutARolledFoundation" {
			continue
		}
		for node := range ast.Preorder(fn.Body) {
			call, ok := node.(*ast.CallExpr)
			if !ok {
				continue
			}
			name, ok := call.Fun.(*ast.Ident)
			if !ok || name.Name != "checkFleetOperationFoundation" || len(call.Args) < 4 {
				continue
			}
			for node := range ast.Preorder(call.Args[3]) {
				ret, ok := node.(*ast.ReturnStmt)
				if !ok || len(ret.Results) != 1 {
					continue
				}
				if selected, ok := ret.Results[0].(*ast.CallExpr); ok {
					if selector, ok := selected.Fun.(*ast.SelectorExpr); ok && selector.Sel.Name == "Tag" {
						if pkg, ok := selector.X.(*ast.Ident); ok && pkg.Name == "releasebaseline" {
							return
						}
					}
				}
			}
		}
	}
	t.Fatal("the fleet foundation gate must return releasebaseline.Tag from its baseline callback")
}
