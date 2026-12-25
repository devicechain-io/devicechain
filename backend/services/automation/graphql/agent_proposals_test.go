// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package graphql

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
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
