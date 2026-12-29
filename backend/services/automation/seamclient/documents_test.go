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

var topLevelField = regexp.MustCompile(`^(?:query|mutation) \w+(?:\([^)]*\))? \{\s*(\w+)[ (]`)

// seamQueries are the seam queries device-management serves and the operation each is
// counted under: all of them, and nothing else, is what the client may send.
var seamQueries = map[string]string{
	"configurationKeyStateDigest": OpDigest,
	"groupTargetsIntersect":       OpIntersect,
	"configurationKeyState":       OpPage,
	"previewIntentBulkChange":     OpPreview,
	"bulkChangeGranteeStanding":   OpStanding,
	"intentBulkChangeReadiness":   OpReadiness,
	"configurationKeyStateCounts": OpCounts,
	"inspectOutcomeTarget":        OpOutcomes,
	"observeOutcomes":             OpOutcomes,
	"intentPermits":               OpPermits,
	"outcomePermits":              OpPermits,
	"confirmOutcomePermit":        OpPermits,
	"offerOutcomeExecution":       OpOffer,
	"revokeOutcomeOffer":          OpWithdraw,
	"offerIntentExecution":        OpOffer,
	"runIntentWave":               OpWave,
	"withdrawIntentPermits":       OpWithdraw,
}

func TestTheAreaSendsOnlyTheExecutionMutations(t *testing.T) {
	var mutations []string
	for _, d := range Documents() {
		if !strings.HasPrefix(d.Text, "query ") {
			mutations = append(mutations, d.Field)
		}
	}
	require.Equal(t, []string{"offerIntentExecution", "runIntentWave", "withdrawIntentPermits", "offerOutcomeExecution", "revokeOutcomeOffer", "confirmOutcomePermit"}, mutations)
}

func TestEverySeamDocumentValidatesAgainstDeviceManagementsTenantSchema(t *testing.T) {
	docs := Documents()
	// Exactly the eight seam queries are registered, each under its own operation, plus the bounded
	// digest and the legacy intersection (the same field and operation, distinct text): a loop over a
	// registry that lost one would validate what is left and pass.
	registered := map[string]string{}
	byText := map[string]bool{}
	for _, d := range docs {
		registered[d.Field] = d.Op
		byText[d.Text] = true
	}
	require.Len(t, docs, 20, "nine seam queries, the eight execution documents, plus the bounded digest, the oversize digest and the legacy intersection")
	require.Len(t, byText, len(docs), "every registered document has distinct text")
	require.Equal(t, seamQueries, registered)
	require.ElementsMatch(t, Ops, []string{OpDigest, OpIntersect, OpPage, OpPreview, OpStanding, OpReadiness, OpCounts, OpOutcomes, OpPermits, OpOffer, OpWave, OpWithdraw},
		"every operation has a document, and every document an operation")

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

	// A rejection's reason is words from another service. The four documents an evaluation
	// sends never select it, so there is nothing to keep; the two that publish sends read it
	// only to refuse with. And a nullable field the client reads by its key must be selected,
	// or its absence would be the document's doing and not device-management's.
	t.Run("the evaluation documents select no reason", func(t *testing.T) {
		for _, d := range []Document{pageDocument, previewDocument, standingDocument, readinessDocument} {
			require.NotContains(t, d.Text, "reason", d.Field)
			require.NotContains(t, d.Text, "refusals", d.Field)
		}
		require.Contains(t, standingDocument.Text, "qualifies")
		require.Contains(t, readinessDocument.Text, "ready")
	})
}

func TestIntentDigestDocumentsAcrossDeviceManagementGenerations(t *testing.T) {
	dir := filepath.Join("..", "..", "device-management", "graphql")
	sdl, served, err := schemaplane.SDLAt(dir, schemaplane.MountTenant)
	require.NoError(t, err)
	require.True(t, served)
	argument := regexp.MustCompile(`(?m)^[ \t]*"""[^\n]*"""\r?\n[ \t]*observationBound: Int\r?\n`)
	oldSDL := argument.ReplaceAllString(sdl, "")
	require.NotEqual(t, sdl, oldSDL, "the compatible resolver must expose the optional bound")
	old, err := graphql.ParseSchema(oldSDL, nil, graphql.UseFieldResolvers())
	require.NoError(t, err)
	current := deviceManagementTenantSchema(t)
	for _, schema := range []*graphql.Schema{old, current} {
		// Both automation generations send this same document with admission at 10,000.
		require.Empty(t, validationErrors(schema, digestQuery))
	}
	require.NotEmpty(t, validationErrors(old, boundedDigestQuery))
	require.Empty(t, validationErrors(current, boundedDigestQuery))

	// The previous release lacks the digest of large values: it refuses that document alone.
	field := regexp.MustCompile(`(?m)^[ \t]*"""[^\n]*"""\r?\n[ \t]*oversizeDigest: String\r?\n`)
	before := field.ReplaceAllString(sdl, "")
	require.NotEqual(t, sdl, before)
	v20, err := graphql.ParseSchema(before, nil, graphql.UseFieldResolvers())
	require.NoError(t, err)
	require.NotEmpty(t, validationErrors(v20, oversizeDigestQuery))
	require.Empty(t, validationErrors(v20, boundedDigestQuery))
}

// The registry is complete: every Document this package builds is one Documents returns, and the
// client sends nothing but a Document's text. A document written as a literal elsewhere, or a query
// string passed straight to the querier, would be sent and never validated above.
func TestTheClientSendsOnlyRegisteredDocuments(t *testing.T) {
	entries, err := os.ReadDir(".")
	require.NoError(t, err)
	fset := token.NewFileSet()
	literals, sends, standingSends := 0, 0, 0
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
				if e.Name() == "promotion_standing.go" {
					standingSends++
					require.Equal(t, "CheckIntentReviewers", fn)
					arg, ok := n.Args[3].(*ast.Ident)
					require.True(t, ok, "the reviewer standing client sends only the registered query")
					require.Equal(t, "reviewStandingQuery", arg.Name)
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
	require.Equal(t, 1, sends, "the device observation client sends from exactly one place")
	require.Equal(t, 1, standingSends, "the reviewer standing client sends from exactly one place")
}
