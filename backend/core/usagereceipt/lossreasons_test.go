// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package usagereceipt

import (
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestLossReasonsNamesEveryLossConstant keeps LossReasons in step with the Lost* constants: a
// reason added to the counter but not to the list would let a usage certificate call a period
// complete without ever being told whether receipts were lost for it.
func TestLossReasonsNamesEveryLossConstant(t *testing.T) {
	file, err := parser.ParseFile(token.NewFileSet(), "batcher.go", nil, 0)
	require.NoError(t, err)
	var declared []string
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			value := spec.(*ast.ValueSpec)
			for i, name := range value.Names {
				if !strings.HasPrefix(name.Name, "Lost") || i >= len(value.Values) {
					continue
				}
				lit, ok := value.Values[i].(*ast.BasicLit)
				require.True(t, ok, "%s must be a string literal", name.Name)
				reason, err := strconv.Unquote(lit.Value)
				require.NoError(t, err)
				declared = append(declared, reason)
			}
		}
	}
	require.NotEmpty(t, declared)
	listed := LossReasons()
	slices.Sort(declared)
	slices.Sort(listed)
	require.Equal(t, declared, listed)
}
