// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"sort"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	gogql "github.com/graph-gophers/graphql-go"
	"github.com/graph-gophers/graphql-go/ast"
	"github.com/stretchr/testify/require"
)

// mutationDocs is one document per served mutation. TestEveryMutationHasADocument holds it equal to
// the SDL's mutation set, so a mutation added to the schema cannot escape the caller tests below.
var mutationDocs = map[string]string{
	"createIntent":       `mutation { createIntent(request: {token: "t", name: "n", spec: "{}"}) { token } }`,
	"replaceIntentDraft": `mutation { replaceIntentDraft(token: "t", spec: "{}", expectedDraftDigest: "d") { token } }`,
	"publishIntent":      `mutation { publishIntent(token: "t", draftDigest: "d") { token } }`,
	"rollbackIntent":     `mutation { rollbackIntent(token: "t", version: 1) { token } }`,
	"suspendIntent":      `mutation { suspendIntent(token: "t") { token } }`,
	"resumeIntent":       `mutation { resumeIntent(token: "t") { token } }`,
	"retireIntent":       `mutation { retireIntent(token: "t") { token } }`,
}

var queryDocs = map[string]string{
	"intent":         `{ intent(token: "t") { token } }`,
	"intents":        `{ intents(criteria: {pageNumber: 1, pageSize: 10}) { results { token } } }`,
	"intentVersions": `{ intentVersions(token: "t", criteria: {pageNumber: 1, pageSize: 10}) { results { version } } }`,
}

// served returns the names of the root fields of one operation type ("query" or "mutation"),
// read from the served SDL itself.
func served(t *testing.T, op string) []string {
	t.Helper()
	sch, err := gogql.ParseSchema(SchemaContent, nil)
	require.NoError(t, err)
	root, ok := sch.ASTSchema().RootOperationTypes[op].(*ast.ObjectTypeDefinition)
	require.True(t, ok, "the schema serves a %s root", op)
	var names []string
	for _, f := range root.Fields {
		names = append(names, f.Name)
	}
	sort.Strings(names)
	return names
}

func keys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func TestEveryMutationHasADocument(t *testing.T) {
	require.Equal(t, served(t, "mutation"), keys(mutationDocs))
	require.Len(t, mutationDocs, 7, "the seven mutations of the intent resource")
	q := served(t, "query")
	for name := range queryDocs {
		require.Contains(t, q, name)
	}
}

func exec(t *testing.T, r *SchemaResolver, ctx context.Context, doc string) []error {
	t.Helper()
	resp := gqlcore.MustParseSchema(SchemaContent, r).Exec(ctx, doc, "", nil)
	errs := make([]error, len(resp.Errors))
	for i, e := range resp.Errors {
		errs[i] = e
	}
	return errs
}

func person(tenant string, authorities ...auth.Authority) context.Context {
	grants := make([]string, len(authorities))
	for i, a := range authorities {
		grants[i] = string(a)
	}
	return auth.WithClaims(core.WithTenant(context.Background(), tenant),
		&auth.Claims{Tenant: tenant, Username: "jane", TokenType: auth.TokenTypeAccess, Authorities: grants})
}

var everything = []auth.Authority{auth.IntentWrite, auth.IntentRead, auth.DeviceRead, auth.AlarmWrite}

// Every served mutation refuses an agent-origin token and a service token AGENT_NOT_PERMITTED,
// whatever authorities they hold, before the lifecycle gate is asked; a scoped member is refused
// too. The control: a person with the authorities passes the caller and meets the missing store
// (DEPENDENCY_UNAVAILABLE), so the refusals above are the caller's, not the store's.
func TestEveryMutationRefusesAgentsAndServiceTokens(t *testing.T) {
	asked := 0
	r := &SchemaResolver{Lifecycle: &Lifecycle{Strict: func(string) bool { asked++; return false }}}
	all := []string{string(auth.AuthorityAll)}
	callers := map[string]context.Context{
		"oauth client": auth.WithClaims(core.WithTenant(context.Background(), "acme"),
			&auth.Claims{Tenant: "acme", TokenType: auth.TokenTypeAccess, ClientId: "agent", Authorities: all}),
		"oauth scope": auth.WithClaims(core.WithTenant(context.Background(), "acme"),
			&auth.Claims{Tenant: "acme", TokenType: auth.TokenTypeAccess, Scope: "mcp:read", Authorities: all}),
		"service token": auth.WithClaims(core.WithTenant(context.Background(), "acme"),
			&auth.Claims{Tenant: "acme", TokenType: auth.TokenTypeService, Authorities: all}),
	}
	for name, doc := range mutationDocs {
		for who, ctx := range callers {
			errs := exec(t, r, ctx, doc)
			require.Equal(t, CodeAgentNotPermitted, code(t, errs), "%s by %s", name, who)
		}
		scoped := auth.WithClaims(core.WithTenant(context.Background(), "acme"), &auth.Claims{Tenant: "acme",
			TokenType: auth.TokenTypeAccess, Authorities: all, ScopeAnchors: []string{"customer:acme"}})
		errs := exec(t, r, scoped, doc)
		require.Len(t, errs, 1)
		require.ErrorIs(t, errs[0], auth.ErrScopeUnsupported, name)
	}
	require.Zero(t, asked, "a refused caller reached the lifecycle gate")

	for name, doc := range mutationDocs {
		errs := exec(t, r, person("acme", everything...), doc)
		require.Equal(t, CodeDependencyUnavailable, code(t, errs), "control: %s", name)
	}
	require.NotZero(t, asked)
}

// Each mutation needs exactly the authorities the design names: intent:write (any-of alarm:write
// for suspend), plus device:read for publish and rollback. A person missing one is FORBIDDEN; a
// person holding exactly them passes the caller.
func TestEachMutationNeedsItsAuthorities(t *testing.T) {
	r := &SchemaResolver{Lifecycle: activeLifecycle()}
	needs := map[string][][]auth.Authority{
		"createIntent":       {{auth.IntentWrite}},
		"replaceIntentDraft": {{auth.IntentWrite}},
		"publishIntent":      {{auth.IntentWrite, auth.DeviceRead}},
		"rollbackIntent":     {{auth.IntentWrite, auth.DeviceRead}},
		"suspendIntent":      {{auth.IntentWrite}, {auth.AlarmWrite}},
		"resumeIntent":       {{auth.IntentWrite}},
		"retireIntent":       {{auth.IntentWrite}},
	}
	require.Equal(t, keys(mutationDocs), func() []string {
		out := make([]string, 0, len(needs))
		for k := range needs {
			out = append(out, k)
		}
		sort.Strings(out)
		return out
	}())
	for name, sets := range needs {
		for _, set := range sets {
			errs := exec(t, r, person("acme", set...), mutationDocs[name])
			require.Equal(t, CodeDependencyUnavailable, code(t, errs), "%s with %v passes the caller", name, set)
			// Drop each authority of the set in turn: refused.
			for i := range set {
				less := append(append([]auth.Authority{}, set[:i]...), set[i+1:]...)
				errs := exec(t, r, person("acme", less...), mutationDocs[name])
				require.Len(t, errs, 1)
				require.ErrorIs(t, errs[0], auth.ErrForbidden, "%s without %s", name, set[i])
			}
		}
	}
	// alarm:write suspends and does nothing else.
	for name, doc := range mutationDocs {
		if name == "suspendIntent" {
			continue
		}
		errs := exec(t, r, person("acme", auth.AlarmWrite, auth.IntentRead, auth.DeviceRead), doc)
		require.Len(t, errs, 1)
		require.ErrorIs(t, errs[0], auth.ErrForbidden, "%s with alarm:write", name)
	}
}

// The intent reads take intent:read and refuse a service token, like automationInfo.
func TestTheIntentReadsAreGated(t *testing.T) {
	r := &SchemaResolver{Lifecycle: activeLifecycle()}
	service := auth.WithClaims(core.WithTenant(context.Background(), "acme"),
		&auth.Claims{Tenant: "acme", TokenType: auth.TokenTypeService, Authorities: []string{string(auth.AuthorityAll)}})
	for name, doc := range queryDocs {
		errs := exec(t, r, service, doc)
		require.Len(t, errs, 1)
		require.ErrorIs(t, errs[0], auth.ErrForbidden, name)
		errs = exec(t, r, person("acme", auth.IntentWrite, auth.DeviceRead), doc)
		require.Len(t, errs, 1)
		require.ErrorIs(t, errs[0], auth.ErrForbidden, "%s without intent:read", name)
		errs = exec(t, r, person("acme", auth.IntentRead), doc)
		require.Equal(t, CodeDependencyUnavailable, code(t, errs), "control: %s", name)
	}
}
