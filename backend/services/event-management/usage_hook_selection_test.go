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

// The wiring test builds eventStoreReady itself, so it cannot see whether the service
// hands that hook to core/service. Read the production spec: the AfterRdb field of the
// service.Spec's Rdb-owning literal must be a call to eventStoreReady.
func TestProductionAfterRdbIsTheEventStoreHook(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	require.NoError(t, err)
	var found int
	ast.Inspect(file, func(n ast.Node) bool {
		kv, ok := n.(*ast.KeyValueExpr)
		if !ok {
			return true
		}
		if key, ok := kv.Key.(*ast.Ident); !ok || key.Name != "AfterRdb" {
			return true
		}
		found++
		call, ok := kv.Value.(*ast.CallExpr)
		require.True(t, ok, "AfterRdb must be a call to eventStoreReady")
		fn, ok := call.Fun.(*ast.Ident)
		require.True(t, ok && fn.Name == "eventStoreReady", "AfterRdb must be wrapped by eventStoreReady")
		return true
	})
	require.Equal(t, 1, found, "exactly one AfterRdb is set in the production spec")
}
