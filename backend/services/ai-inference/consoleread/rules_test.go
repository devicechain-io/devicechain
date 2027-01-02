// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package consoleread

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/callerread/callerreadtest"
	"github.com/devicechain-io/dc-microservice/graphql/schemaplane"
	graphql "github.com/graph-gophers/graphql-go"
	"github.com/stretchr/testify/require"
)

// Each member of the whole tenant sees that tenant's draft rules, field for field. An enabled
// draft is never called live, whether or not its profile has a published version.
func TestDraftRulesAreTheCallersAndSayTheyAreDrafts(t *testing.T) {
	world := callerreadtest.New(t)
	r := NewAt(world.URL)
	version := 3
	hot := DraftRuleCard{Token: "hot", Profile: "pump", UpdatedAt: "2026-11-01T00:00:00Z", Name: Text{"A hot pump", SourceOperator},
		Description: Text{Source: SourceOperator}, Definition: Text{`{"type":"threshold","when":"temp > 80"}`, SourceOperator},
		EnabledInDraft: true, Publication: PublishedVersionMayDiffer, ActiveVersion: &version}
	idle := DraftRuleCard{Token: "idle", Profile: "valve", UpdatedAt: "2026-11-01T00:00:00Z",
		Name: Text{callerreadtest.HostileTexts[0], SourceOperator}, Description: Text{Source: SourceOperator},
		Definition: Text{`{"type":"absence"}`, SourceOperator}, EnabledInDraft: true, Publication: NeverPublished}

	rules, err := r.DraftRules(caller(t, world, "a-all"), []string{"hot", "idle", "absent"})
	require.NoError(t, err)
	require.Equal(t, Section[DraftRuleCard]{Known: true, Rows: []DraftRuleCard{hot, idle}, Total: 2}, rules)
	rules, err = r.DraftRulesOfProfile(caller(t, world, "a-all"), "valve", 1)
	require.NoError(t, err)
	require.Equal(t, Section[DraftRuleCard]{Known: true, Rows: []DraftRuleCard{idle}, Total: 1}, rules)

	rules, err = r.DraftRules(caller(t, world, "b-all"), []string{"hot", "idle"})
	require.NoError(t, err)
	require.Len(t, rules.Rows, 1)
	require.Equal(t, "B hot pump", rules.Rows[0].Name.Value)
	require.False(t, rules.Rows[0].EnabledInDraft)
}

// A member limited to a customer, and one without device:read, are refused: not told "no rules".
func TestDraftRulesAreRefusedNotEmpty(t *testing.T) {
	world := callerreadtest.New(t)
	r := NewAt(world.URL)
	for _, name := range []string{"a-south", "a-north", "a-no-devices"} {
		rules, err := r.DraftRules(caller(t, world, name), []string{"hot"})
		require.Error(t, err, name)
		require.False(t, rules.Known, name)
		rules, err = r.DraftRulesOfProfile(caller(t, world, name), "", 1)
		require.Error(t, err, name)
		require.False(t, rules.Known, name)
	}
	world.Bearers()
	_, err := r.DraftRules(caller(t, world, "a-all"), make([]string, MaxRows+1))
	require.ErrorIs(t, err, ErrTokens)
	_, err = r.DraftRulesOfProfile(t.Context(), "", 1)
	require.ErrorIs(t, err, auth.ErrUnauthenticated)
	require.Empty(t, world.Bearers())
}

func TestALongDefinitionIsVisiblyCut(t *testing.T) {
	rules := draftRuleCards([]draftRule{{Definition: strings.Repeat("x", maxDefinitionRunes+1)}})
	require.Equal(t, strings.Repeat("x", maxDefinitionRunes)+"…", rules[0].Definition.Value)
}

// The rule documents are valid for the schema device-management serves, and leave the canvas
// document and the other authoring data alone. The MCP server validates the shared documents.
// Run with -count=1 after a schema edit: Go's test cache does not track the other module's file.
func TestRuleDocumentsMatchTheServedSchema(t *testing.T) {
	sdl, served, err := schemaplane.SDLAt(filepath.Join("..", "..", "device-management", "graphql"), schemaplane.MountTenant)
	require.NoError(t, err)
	require.True(t, served)
	schema, err := graphql.ParseSchema(sdl, nil, graphql.UseFieldResolvers())
	require.NoError(t, err)
	for _, doc := range []string{draftRulesByToken, draftRulesOfProfile} {
		for _, e := range schema.Validate(doc) {
			// Raised only because no variable values are given here.
			require.Equal(t, "VariablesOfCorrectType", e.Rule, e.Message)
		}
		for _, field := range []string{"authoringGraph", "metadata", "authoredVia"} {
			require.NotContains(t, doc, field)
		}
	}
}
