// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package seamclient

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/graphql/schemaplane"
	graphql "github.com/graph-gophers/graphql-go"
	gqlerrors "github.com/graph-gophers/graphql-go/errors"
	"github.com/stretchr/testify/require"
)

// The seam documents are strings the compiler does not read, validated by a schema in another
// module, so a field device-management renamed would compile here and fail only at runtime, as
// DEPENDENCY_UNAVAILABLE on every publish. This file asks the schema device-management SERVES at
// its tenant mount, the one the client posts to, with the server's own validator.
//
// 🔴 RUN WITH -count=1 AFTER TOUCHING device-management's SCHEMA: the SDL lives outside this
// module and Go's test cache does not track it.

func deviceManagementTenantSchema(t *testing.T) *graphql.Schema {
	t.Helper()
	dir := filepath.Join("..", "..", "device-management", "graphql")
	sdl, served, err := schemaplane.SDLAt(dir, schemaplane.MountTenant)
	require.NoError(t, err)
	require.True(t, served, "device-management serves no schema at %s; a test that parsed nothing would validate everything", schemaplane.MountTenant)
	s, err := graphql.ParseSchema(sdl, nil, graphql.UseFieldResolvers())
	require.NoError(t, err)
	return s
}

// validationErrors validates a document with no variable values; the one rule dropped is the
// one every required variable trips when given none.
func validationErrors(s *graphql.Schema, text string) []*gqlerrors.QueryError {
	var kept []*gqlerrors.QueryError
	for _, e := range s.Validate(text) {
		if e.Rule != "VariablesOfCorrectType" {
			kept = append(kept, e)
		}
	}
	return kept
}

var topLevelField = regexp.MustCompile(`(?s)^query \w+\([^)]*\) \{\s*(\w+)\(`)

func TestEverySeamDocumentValidatesAgainstDeviceManagementsTenantSchema(t *testing.T) {
	docs := Documents()
	// Floor: the two queries publish sends are registered, under their operations.
	byField := map[string]Document{}
	byText := map[string]bool{}
	for _, d := range docs {
		byField[d.Field] = d
		byText[d.Text] = true
	}
	require.Equal(t, OpDigest, byField["configurationKeyStateDigest"].Op)
	require.Equal(t, OpIntersect, byField["groupTargetsIntersect"].Op)
	require.Len(t, byField, 2, "publish uses digest and intersection")
	require.Len(t, byText, len(docs), "every registered document has distinct text")
	require.Len(t, docs, 3, "digest, counted intersection, legacy intersection")

	s := deviceManagementTenantSchema(t)
	for _, d := range docs {
		require.Empty(t, validationErrors(s, d.Text), "%s", d.Field)
		m := topLevelField.FindStringSubmatch(d.Text)
		require.NotNil(t, m, "%s: not a single named query", d.Field)
		require.Equal(t, d.Field, m[1], "the answer is read from data[Field], so Field must be what the document selects")
		require.Contains(t, Ops, d.Op)
	}

	t.Run("control: an unknown field survives the variable filter", func(t *testing.T) {
		bad := strings.Replace(digestQuery, "oversizeCount", "noSuchCount", 1)
		errs := validationErrors(s, bad)
		require.Len(t, errs, 1)
		require.Equal(t, "FieldsOnCorrectTypeRule", errs[0].Rule)
	})
}

// The registry is complete: every Document this package builds is one Documents returns, and the
// client sends nothing but a Document's text. A document written as a literal elsewhere, or a query
// string passed straight to the querier, would be sent and never validated above.
func TestTheClientSendsOnlyRegisteredDocuments(t *testing.T) {
	entries, err := os.ReadDir(".")
	require.NoError(t, err)
	fset := token.NewFileSet()
	literals, sends := 0, 0
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, e.Name(), nil, 0)
		require.NoError(t, err)
		var fn string
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.FuncDecl:
				fn = n.Name.Name
			case *ast.CompositeLit:
				if id, ok := n.Type.(*ast.Ident); ok && id.Name == "Document" {
					literals++
				}
			case *ast.CallExpr:
				sel, ok := n.Fun.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "Query" {
					return true
				}
				sends++
				require.Equal(t, "query", fn, "%s: only query sends", fset.Position(n.Pos()))
				arg, ok := n.Args[3].(*ast.SelectorExpr)
				require.True(t, ok && arg.Sel.Name == "Text", "%s: the query text is a Document's", fset.Position(n.Pos()))
			}
			return true
		})
	}
	require.Equal(t, len(Documents()), literals, "a Document built outside the registry")
	require.Equal(t, 1, sends, "the client sends from exactly one place")
}
