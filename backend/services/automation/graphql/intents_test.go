// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"sort"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-automation/model"
	"github.com/devicechain-io/dc-automation/schema"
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
	"publishOutcomeIntent":     `mutation { publishOutcomeIntent(token: "t", spec: "{}", expectedVersion: 1, targetDigest: "d") { version } }`,
	"retireOutcomeIntent":      `mutation { retireOutcomeIntent(token: "t", version: 1) }`,
	"createIntent":             `mutation { createIntent(request: {token: "t", name: "n", spec: "{}"}) { token } }`,
	"replaceIntentDraft":       `mutation { replaceIntentDraft(token: "t", spec: "{}", expectedDraftDigest: "d") { token } }`,
	"publishIntent":            `mutation { publishIntent(token: "t", draftDigest: "d") { token } }`,
	"rollbackIntent":           `mutation { rollbackIntent(token: "t", version: 1) { token } }`,
	"suspendIntent":            `mutation { suspendIntent(token: "t") { token } }`,
	"resumeIntent":             `mutation { resumeIntent(token: "t") { token } }`,
	"retireIntent":             `mutation { retireIntent(token: "t") { token } }`,
	"setIntentActuationPolicy": `mutation { setIntentActuationPolicy(enabled: true) { enabled } }`,
	"requestIntentActivation":  `mutation { requestIntentActivation(token: "t", version: 1, evidenceDigest: "d") { digest } }`,
	"approveIntentActivation":  `mutation { approveIntentActivation(token: "t", version: 1, approvalDigest: "d", round: 1) { digest } }`,
	"declineOutcomeReview":     `mutation { declineOutcomeReview(token: "t", version: 1, approvalDigest: "d", round: 1) { digest } }`,
	"prepareIntentExecution":   `mutation { prepareIntentExecution(token: "t", version: 1, approvalDigest: "d") { state } }`,
	"revokeIntentApproval":     `mutation { revokeIntentApproval(token: "t", approvalDigest: "d") { digest } }`,
	"approveAgentProposal":     `mutation { approveAgentProposal(token: "t", digest: "d") { token } }`,
	"rejectAgentProposal":      `mutation { rejectAgentProposal(token: "t") { token } }`,
}

// agentMutation is the one mutation an agent may call, and nobody else
// (TestOnlyAnAgentProposesAnIntent). It creates no intent.
const agentMutation = "proposeIntent"

var queryDocs = map[string]string{
	"intent":                `{ intent(token: "t") { token } }`,
	"intents":               `{ intents(criteria: {pageNumber: 1, pageSize: 10}) { results { token } } }`,
	"intentVersions":        `{ intentVersions(token: "t", criteria: {pageNumber: 1, pageSize: 10}) { results { version } } }`,
	"intentPlans":           `{ intentPlans(token: "t", criteria: {pageNumber: 1, pageSize: 10}) { results { version } } }`,
	"intentShadowReport":    `{ intentShadowReport(token: "t", from: "2026-01-01T00:00:00Z") { plansRecorded } }`,
	"intentEvents":          `{ intentEvents(token: "t") { nextCursor } }`,
	"intentActuationPolicy": `{ intentActuationPolicy { enabled activationServed } }`,
	"agentProposals":        `{ agentProposals(criteria: {pageNumber: 1, pageSize: 10}) { results { token } } }`,
	"agentProposal":         `{ agentProposal(token: "t") { token } }`,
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
	all := append(keys(mutationDocs), agentMutation)
	sort.Strings(all)
	require.Equal(t, served(t, "mutation"), all)
	require.Len(t, mutationDocs, 17)
	require.NotContains(t, served(t, "mutation"), "activateIntent")
	require.Contains(t, served(t, "query"), "previewIntentActivation")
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
		&auth.Claims{Tenant: tenant, Username: "jane", SessionID: "session", TokenType: auth.TokenTypeAccess, Authorities: grants})
}

var everything = []auth.Authority{auth.IntentWrite, auth.IntentRead, auth.DeviceRead, auth.AlarmWrite,
	auth.IntentActuationPolicy, auth.DeviceWrite, auth.FleetOperate}

// Every served mutation refuses an agent-origin token and a service token AGENT_NOT_PERMITTED,
// whatever authorities they hold, before the lifecycle gate is asked; a scoped member is refused
// too. The control: a person with the authorities passes the caller and meets the missing store
// (DEPENDENCY_UNAVAILABLE), so the refusals above are the caller's, not the store's.
func TestEveryMutationRefusesAgentsAndServiceTokens(t *testing.T) {
	asked := 0
	r := &SchemaResolver{Lifecycle: &Lifecycle{Strict: func(string) bool { asked++; return false }}, BoundaryHeld: held}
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
	r := &SchemaResolver{Lifecycle: activeLifecycle(), BoundaryHeld: held}
	needs := map[string][][]auth.Authority{
		"publishOutcomeIntent":     {{auth.IntentWrite, auth.DeviceRead}},
		"retireOutcomeIntent":      {{auth.IntentWrite}},
		"createIntent":             {{auth.IntentWrite}},
		"replaceIntentDraft":       {{auth.IntentWrite}},
		"publishIntent":            {{auth.IntentWrite, auth.DeviceRead}},
		"rollbackIntent":           {{auth.IntentWrite, auth.DeviceRead}},
		"suspendIntent":            {{auth.IntentWrite}, {auth.AlarmWrite}},
		"resumeIntent":             {{auth.IntentWrite}},
		"retireIntent":             {{auth.IntentWrite}},
		"setIntentActuationPolicy": {{auth.IntentActuationPolicy}},
		"requestIntentActivation":  {{auth.IntentWrite, auth.DeviceRead}},
		"approveIntentActivation":  {{auth.IntentRead, auth.DeviceRead, auth.DeviceWrite, auth.FleetOperate}},
		"declineOutcomeReview":     {{auth.IntentRead, auth.DeviceRead, auth.DeviceWrite, auth.FleetOperate}},
		"prepareIntentExecution":   {{auth.IntentActuationPolicy}},
		"revokeIntentApproval":     {{auth.IntentWrite}},
		"approveAgentProposal":     {{auth.IntentWrite, auth.DeviceRead}},
		"rejectAgentProposal":      {{auth.IntentWrite, auth.DeviceRead}},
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

func TestOutcomeReviewScopeBeforeLookup(t *testing.T) {
	r, _ := previewPlane(t)
	require.NoError(t, schema.NewOutcomesSchema().Migrate(r.IntentStore.RDB.Database))
	r.IntentStore.OutcomePreview = true
	scoped := auth.WithClaims(core.WithTenant(t.Context(), "acme"), &auth.Claims{
		Tenant: "acme", Username: "jane", TokenType: auth.TokenTypeAccess,
		Authorities: []string{string(auth.AuthorityAll)}, ScopeAnchors: []string{"customer:acme"}})
	for _, name := range []string{"requestIntentActivation", "approveIntentActivation", "declineOutcomeReview", "prepareIntentExecution", "revokeIntentApproval"} {
		doc := strings.Replace(mutationDocs[name], `"d"`, `"outcome:sha256:`+strings.Repeat("a", 64)+`"`, 1)
		errs := exec(t, r, scoped, doc)
		require.Len(t, errs, 1)
		require.ErrorIs(t, errs[0], auth.ErrScopeUnsupported, name)
		if name == "revokeIntentApproval" {
			reviewer := person("acme", auth.IntentRead, auth.DeviceRead, auth.DeviceWrite, auth.FleetOperate)
			require.ErrorIs(t, exec(t, r, reviewer, doc)[0], auth.ErrForbidden)
		}
	}
}

func held() bool    { return true }
func notHeld() bool { return false }

// stoppingMutations are the mutations that can only stop an intent. They are the ONLY ones served
// while the broker boundary is not held: a person must be able to stop an intent exactly then.
var stoppingMutations = map[string]bool{"suspendIntent": true, "retireIntent": true, "revokeIntentApproval": true,
	"rejectAgentProposal": true, "retireOutcomeIntent": true}

// While the broker boundary is not held, every mutation that could lead an intent to act is
// refused BOUNDARY_NOT_HELD before the lifecycle gate is asked, and the two that only stop an
// intent pass the caller. A plane built with no watcher (nil) refuses the same way: there is no
// always-held default. The control: with the boundary held, every mutation passes the caller and
// meets the missing store, so the refusals are the boundary's.
func TestTheMutationsThatCouldActRefuseWhileTheBoundaryIsNotHeld(t *testing.T) {
	for k := range stoppingMutations {
		require.Contains(t, mutationDocs, k)
	}
	for label, boundary := range map[string]func() bool{"not held": notHeld, "no watcher": nil} {
		asked := 0
		r := &SchemaResolver{BoundaryHeld: boundary, Lifecycle: &Lifecycle{
			Strict: func(string) bool { asked++; return false }, Deleted: func(string) bool { return false }}}
		for name, doc := range mutationDocs {
			before := asked
			errs := exec(t, r, person("acme", everything...), doc)
			if stoppingMutations[name] {
				require.Equal(t, CodeDependencyUnavailable, code(t, errs), "%s (%s) stops an intent and stays served", name, label)
				require.Greater(t, asked, before, "%s reached the lifecycle gate", name)
				continue
			}
			require.Equal(t, CodeBoundaryNotHeld, code(t, errs), "%s (%s)", name, label)
			require.Equal(t, before, asked, "%s (%s) asked user-management before refusing on the boundary", name, label)
		}
	}

	r := &SchemaResolver{BoundaryHeld: held, Lifecycle: activeLifecycle()}
	for name, doc := range mutationDocs {
		require.Equal(t, CodeDependencyUnavailable, code(t, exec(t, r, person("acme", everything...), doc)), "control: %s", name)
	}
}

// The boundary is read only after the caller's authorities: a caller who may not make the change
// is FORBIDDEN, and learns nothing about the broker. The reads stay served.
func TestTheBoundaryIsReadAfterTheAuthorities(t *testing.T) {
	r := &SchemaResolver{BoundaryHeld: notHeld, Lifecycle: activeLifecycle()}
	for name, doc := range mutationDocs {
		errs := exec(t, r, person("acme", auth.IntentRead), doc)
		require.Len(t, errs, 1)
		require.ErrorIs(t, errs[0], auth.ErrForbidden, name)
	}
	for name, doc := range queryDocs {
		require.Equal(t, CodeDependencyUnavailable, code(t, exec(t, r, person("acme", auth.IntentRead), doc)),
			"%s is a read and is served whatever the boundary", name)
	}
}

// previewIntentActivation is a read that also needs device:read, so it is not in queryDocs (whose
// control holds intent:read alone). It refuses a service token and each missing authority.
func TestThePromotionPreviewIsGated(t *testing.T) {
	const doc = `{ previewIntentActivation(token: "t", version: 1) { digest } }`
	r := &SchemaResolver{Lifecycle: activeLifecycle()}
	service := auth.WithClaims(core.WithTenant(context.Background(), "acme"),
		&auth.Claims{Tenant: "acme", TokenType: auth.TokenTypeService, Authorities: []string{string(auth.AuthorityAll)}})
	for name, ctx := range map[string]context.Context{
		"service token":       service,
		"without device:read": person("acme", auth.IntentRead),
		"without intent:read": person("acme", auth.DeviceRead, auth.IntentWrite),
	} {
		errs := exec(t, r, ctx, doc)
		require.Len(t, errs, 1, name)
		require.ErrorIs(t, errs[0], auth.ErrForbidden, name)
	}
	require.Equal(t, CodeDependencyUnavailable, code(t, exec(t, r, person("acme", auth.IntentRead, auth.DeviceRead), doc)), "control")
}

// intentApprovalsWaiting takes the four authorities approving takes.
func TestTheWaitingReviewsAreGated(t *testing.T) {
	const doc = `{ intentApprovalsWaiting { limited reviews { token cohortSize requiredApprovals approval { version digest round } } } }`
	r := &SchemaResolver{Lifecycle: activeLifecycle()}
	all := []auth.Authority{auth.IntentRead, auth.DeviceRead, auth.DeviceWrite, auth.FleetOperate}
	for i, missing := range all {
		held := append(append([]auth.Authority{}, all[:i]...), all[i+1:]...)
		errs := exec(t, r, person("acme", held...), doc)
		require.Len(t, errs, 1, "without %s", missing)
		require.ErrorIs(t, errs[0], auth.ErrForbidden, "without %s", missing)
	}
	require.Equal(t, CodeDependencyUnavailable, code(t, exec(t, r, person("acme", all...), doc)), "control")
}

func TestOutcomeInboxFailurePreservesFixedReviews(t *testing.T) {
	r, _ := previewPlane(t)
	api := r.IntentStore
	ctx := person("acme", auth.IntentRead, auth.DeviceRead, auth.DeviceWrite, auth.FleetOperate)
	api.PromotionInstallation = func() (string, error) { return "installation", nil }
	require.NoError(t, schema.NewIntentReconcileSchema().Migrate(api.RDB.Database))
	require.NoError(t, schema.NewOutcomesSchema().Migrate(api.RDB.Database))
	_, err := api.SetIntentActuationPolicy(ctx, true, "owner")
	require.NoError(t, err)
	require.NoError(t, api.RDB.Database.Exec("INSERT INTO outcome_runtime (tenant_id, claim_gen, claim_until, due_at, state) VALUES ('acme', 0, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP, 'bad')").Error)

	s := gqlcore.MustParseSchema(SchemaContent, r)
	const fixed = `limited reviews { token approval { version digest round } }`
	const both = `{ intentApprovalsWaiting { ` + fixed + ` outcomes {
		limited reviews { token cohortSize requiredApprovals approval { digest }
			reviewedEvidence { coveredMinutes decisionsDigest } }
	} } }`
	const empty = `{"intentApprovalsWaiting":{"limited":false,"reviews":[],"outcomes":{"limited":false,"reviews":[]}}}`
	resp := s.Exec(ctx, both, "", nil)
	require.Empty(t, resp.Errors)
	require.JSONEq(t, empty, string(resp.Data))

	api.OutcomePreview = true
	legacy := s.Exec(ctx, "{ intentApprovalsWaiting { "+fixed+" } }", "", nil)
	require.Empty(t, legacy.Errors)
	require.JSONEq(t, `{"intentApprovalsWaiting":{"limited":false,"reviews":[]}}`, string(legacy.Data))
	resp = s.Exec(ctx, both, "", nil)
	require.Len(t, resp.Errors, 1)
	require.Contains(t, resp.Errors[0].Message, model.ErrClaimLost.Error())
	require.JSONEq(t, `{"intentApprovalsWaiting":{"limited":false,"reviews":[],"outcomes":null}}`, string(resp.Data))
}
