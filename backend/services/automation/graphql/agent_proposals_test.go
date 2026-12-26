// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-automation/model"
	"github.com/devicechain-io/dc-automation/schema"
	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/partialupdatetest"
	"github.com/stretchr/testify/require"
)

const proposeDoc = `mutation { proposeIntent(input: {token: "t", name: "n", spec: "{}", requestId: "r"}) { status } }`

func agentCtx(authorities ...auth.Authority) context.Context {
	grants := make([]string, len(authorities))
	for i, a := range authorities {
		grants[i] = string(a)
	}
	return auth.WithClaims(core.WithTenant(context.Background(), "acme"), &auth.Claims{Tenant: "acme", Username: "jane",
		ClientId: "agent", TokenType: auth.TokenTypeAccess, Authorities: grants})
}

// proposeIntent takes an agent's token holding intent:propose and device:read, and nothing else. The
// control meets the missing store, so the refusals are the caller's.
func TestOnlyAnAgentProposesAnIntent(t *testing.T) {
	r := &SchemaResolver{Lifecycle: activeLifecycle(), BoundaryHeld: held}
	service := auth.WithClaims(core.WithTenant(context.Background(), "acme"),
		&auth.Claims{Tenant: "acme", TokenType: auth.TokenTypeService, Authorities: []string{string(auth.AuthorityAll)}})
	for name, ctx := range map[string]context.Context{
		"a person holding everything": person("acme", append([]auth.Authority{auth.IntentPropose, auth.AuthorityAll}, everything...)...),
		"a service token":             service,
		"an agent with intent:write":  agentCtx(auth.IntentWrite, auth.DeviceRead),
		"an agent with *":             agentCtx(auth.AuthorityAll),
		"an agent without devices":    agentCtx(auth.IntentPropose),
	} {
		errs := exec(t, r, ctx, proposeDoc)
		require.Len(t, errs, 1, name)
		require.ErrorIs(t, errs[0], auth.ErrForbidden, name)
	}
	agent := agentCtx(auth.IntentPropose, auth.DeviceRead)
	require.Equal(t, CodeDependencyUnavailable, code(t, exec(t, r, agent, proposeDoc)), "control")

	// The proposing agent reads the ledger, and still may not decide or write.
	require.Equal(t, CodeDependencyUnavailable, code(t, exec(t, r, agent, queryDocs["agentProposal"])))
	for name, doc := range mutationDocs {
		require.Equal(t, CodeAgentNotPermitted, code(t, exec(t, r, agent, doc)), name)
	}
}

// A tenant the lifecycle gate refuses can neither propose nor read.
func TestAProposingAgentMeetsTheLifecycleGate(t *testing.T) {
	r := &SchemaResolver{BoundaryHeld: held, Lifecycle: &Lifecycle{
		Strict: func(string) bool { return true }, Deleted: func(string) bool { return true }}}
	agent := agentCtx(auth.IntentPropose, auth.DeviceRead)
	for _, doc := range []string{proposeDoc, queryDocs["agentProposals"]} {
		errs := exec(t, r, agent, doc)
		require.Len(t, errs, 1)
		require.NotContains(t, errs[0].Error(), "intent store")
	}
}

type policyStub struct{ verdict actiongate.Verdict }

func (d policyStub) Actuation(context.Context, actiongate.ActuationRequest) (actiongate.ActuationDecision, error) {
	return actiongate.ActuationDecision{Verdict: d.verdict, RequiredApprovals: 1, Reasons: []string{}, Expiry: time.Hour}, nil
}

func (policyStub) Execution(context.Context, actiongate.ExecutionRequest) (actiongate.ExecutionDecision, error) {
	return actiongate.ExecutionDecision{}, errors.New("not asked here")
}

// overlappingSeam says every two targets share a device, or refuses to say.
type overlappingSeam struct {
	countingSeam
	fail error
}

func (s *overlappingSeam) Intersect(context.Context, model.Target, model.Target) (model.IntersectAnswer, error) {
	yes := true
	return model.IntersectAnswer{Intersects: &yes}, s.fail
}

// 🔴 A client granted read-only and act:intents learns of no intent but its own: a refusal by policy
// is asked before the platform looks at anything, and one by overlap does not say which intent.
func TestAProposingAgentLearnsNoOtherIntent(t *testing.T) {
	seam := &overlappingSeam{}
	db := partialupdatetest.NewSQLiteDB(t)
	require.NoError(t, schema.NewIntentsSchema().Migrate(db))
	require.NoError(t, schema.NewIntentPromotionSchema().Migrate(db))
	require.NoError(t, schema.NewAgentProposalsSchema().Migrate(db))
	api := model.NewApi(&rdb.RdbManager{Database: db}, seam)
	r := &SchemaResolver{Lifecycle: activeLifecycle(), BoundaryHeld: held, IntentStore: api}
	jane := person("acme", everything...)
	secret, err := api.Create(jane, model.CreateRequest{Token: "secret-plan", Name: "n", Spec: specDoc("quay")}, "jane")
	require.NoError(t, err)
	_, err = api.Publish(jane, secret.Token, secret.DraftDigest.String, "jane")
	require.NoError(t, err)

	spec, _ := json.Marshal(strings.Replace(specDoc("pier"), `"40"`, `"60"`, 1))
	ask := func(verdict actiongate.Verdict, grants ...auth.Authority) string {
		api.AgentDecider = policyStub{verdict}
		resp := gqlcore.MustParseSchema(SchemaContent, r).Exec(agentCtx(append(grants, auth.IntentPropose, auth.DeviceRead)...),
			`mutation { proposeIntent(input: {token: "mine", name: "n", spec: `+string(spec)+`, requestId: "r", dryRun: true}) {
			verdict reasons targetCount preview { eligibility reason targetCode otherIntentToken memberCount } } }`, "", nil)
		out, err := json.Marshal(resp)
		require.NoError(t, err)
		return string(out)
	}
	before := seam.calls.Load()
	refused := ask(actiongate.VerdictRefuse)
	require.JSONEq(t, `{"data":{"proposeIntent":{"verdict":"REFUSE","reasons":[],"targetCount":0,"preview":null}}}`, refused)
	require.Equal(t, before, seam.calls.Load(), "a refusal by policy looks at nothing")

	blocked := ask(actiongate.VerdictApprove)
	require.Contains(t, blocked, model.CodeOverlappingIntent)
	require.NotContains(t, blocked, "secret-plan")
	require.NotContains(t, blocked, `"memberCount":9`)
	require.Contains(t, ask(actiongate.VerdictApprove, auth.IntentRead), "secret-plan", "control: intent:read names it")

	seam.fail = errors.New("down")
	broken := ask(actiongate.VerdictApprove)
	require.Contains(t, broken, "DEPENDENCY_UNAVAILABLE")
	require.NotContains(t, broken, "secret-plan")
}
