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

// Check callers of the attribute writers as well as the evidence handoff.
// New routes through the writer or its lower-level generation helper must
// have an effect fixture, even if they share the posting implementation.
func TestAttributeEntryPointCoverage(t *testing.T) {
	inventory := map[string][]string{
		"setEntityAttribute":            {"SetEntityAttribute", "writeEdgeRules"},
		"applyAttributePatchTx":         {"setEntityAttribute", "DeleteEntityAttribute", "applyConfigurationDocument", "importFacetValue", "PostFleetLine"},
		"applyConfigurationDocument":    {"RestoreDeviceConfiguration", "CopyDeviceConfiguration"},
		"importFacetValue":              {"ImportFacetValues"},
		"attributeControlRow":           {"applyAttributePatchTx", "prepareConfigurationAdmission"},
		"upsertAttributeOnTx":           {"applyAttributePatchTx"},
		"bumpAttributeGenerationTx":     {"applyAttributePatchTx"},
		"PostFleetLine":                 {"DriveFleetOperation"},
		"observeControlAttributeEffect": {"setEntityAttribute", "DeleteEntityAttribute", "applyConfigurationDocument", "importFacetValue"},
	}
	packages, err := parser.ParseDir(token.NewFileSet(), ".", func(info os.FileInfo) bool {
		return !strings.HasSuffix(info.Name(), "_test.go")
	}, 0)
	require.NoError(t, err)
	callers := map[string][]string{}
	for _, file := range packages["model"].Files {
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			seen := map[string]bool{}
			ast.Inspect(fn.Body, func(node ast.Node) bool {
				call, ok := node.(*ast.CallExpr)
				if !ok {
					return true
				}
				var name string
				switch target := call.Fun.(type) {
				case *ast.SelectorExpr:
					name = target.Sel.Name
				case *ast.Ident:
					name = target.Name
				}
				if inventory[name] != nil {
					seen[name] = true
				}
				return true
			})
			for target := range seen {
				callers[target] = append(callers[target], fn.Name.Name)
			}
		}
	}
	for target, want := range inventory {
		require.ElementsMatch(t, want, callers[target], "live callers of %s need an evidence fixture", target)
	}
}
