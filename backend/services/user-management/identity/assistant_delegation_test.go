// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/stretchr/testify/require"
)

const assistantBase = "https://console.example.invalid/api"

func assistantPolicy() string {
	return strings.Replace(openPolicyJS, agentClient, auth.ConsoleAssistantClientID, 1)
}

func delegationEnv(t *testing.T, rights ...string) (*agentEnv, string) {
	t.Helper()
	e := newAgentEnv(t, rights...)
	require.NoError(t, e.m.SetTokenAudience(config.TokenAudienceConfiguration{AreaBaseUrl: assistantBase}, nil))
	e.publish(t, assistantPolicy())
	return e, consoleAccess(t, e, agentTenant, agentPerson, e.sidOf(t, agentPerson))
}

func consoleAccess(t *testing.T, e *agentEnv, tenant, email string, sid auth.SessionID) string {
	t.Helper()
	token, err := e.m.issuer.IssueTenantAccess(tenant, email, nil, []string{string(auth.AlarmWrite)}, false, "console", auth.WithSessionID(sid))
	require.NoError(t, err)
	return token.Token
}

func assistantCode(t *testing.T, e *agentEnv, access string) string {
	t.Helper()
	code, err := e.m.ConsentAssistant(t.Context(), access, true)
	require.NoError(t, err)
	require.NotEmpty(t, code)
	return code
}

func TestAssistantProposalOnly(t *testing.T) {
	e, access := delegationEnv(t, string(auth.AlarmWrite), string(auth.CommandWrite))
	ctx := t.Context()
	_, err := e.m.ConsentAssistant(ctx, access, false)
	require.Error(t, err)
	code := assistantCode(t, e, access)
	client, err := e.store.OAuthClientByClientId(ctx, auth.ConsoleAssistantClientID)
	require.NoError(t, err)
	require.True(t, client.IsConfidential())
	require.Empty(t, client.RedirectURIs)
	require.Equal(t, []string{auth.ScopeActAlarms}, client.Scopes)

	token, err := e.m.MintAssistantAccess(ctx, access, code)
	require.NoError(t, err)
	c := e.claimsOf(t, token)
	require.Equal(t, agentPerson, c.Username)
	require.Equal(t, agentTenant, c.Tenant)
	require.Equal(t, auth.ConsoleAssistantClientID, c.ClientId)
	require.Equal(t, e.claimsOf(t, access).SessionID, c.SessionID)
	require.Equal(t, auth.ScopeActAlarms, c.Scope)
	require.Equal(t, []string{assistantBase + "/device-management"}, []string(c.Audience))
	require.Equal(t, []string{string(auth.AlarmPropose)}, c.Authorities)
	require.Empty(t, c.ScopeAnchors)
	_, err = e.m.MintAssistantAccess(ctx, access, code)
	require.Error(t, err, "a code is single use")
}

func TestAssistantRequiresConsole(t *testing.T) {
	e, access := delegationEnv(t, string(auth.AlarmWrite))
	agent, err := e.m.MintAssistantAccess(t.Context(), access, assistantCode(t, e, access))
	require.NoError(t, err)
	_, err = e.m.ConsentAssistant(t.Context(), agent, true)
	require.Error(t, err)
	_, err = e.m.ConsentAssistant(t.Context(), "", true)
	require.Error(t, err)
}

func TestAssistantWrongMember(t *testing.T) {
	e, access := delegationEnv(t, string(auth.AlarmWrite))
	const other = "other@example.invalid"
	e.seedMember(t, other, agentTenant, string(auth.AlarmWrite))
	otherAccess := consoleAccess(t, e, agentTenant, other, e.sidOf(t, other))
	assistantCode(t, e, otherAccess) // This member can consent independently.
	_, err := e.m.MintAssistantAccess(t.Context(), otherAccess, assistantCode(t, e, access))
	require.Error(t, err)
}

func TestAssistantWrongTenant(t *testing.T) {
	e, access := delegationEnv(t, string(auth.AlarmWrite))
	e.seedTenant(t, "other")
	_, err := e.store.PublishAgentPolicy(t.Context(), "other", "test", func(*iam.AgentPolicy, *iam.AgentPolicyVersion) (string, string, bool, error) {
		return assistantPolicy(), iam.AgentPolicyOriginPublish, false, nil
	})
	require.NoError(t, err)
	id, err := e.store.IdentityByEmail(t.Context(), agentPerson)
	require.NoError(t, err)
	_, err = e.store.AddMembership(t.Context(), id.ID, "other", id.Memberships[0].TenantRoles)
	require.NoError(t, err)
	other := consoleAccess(t, e, "other", agentPerson, e.claimsOf(t, access).SessionID)
	assistantCode(t, e, other) // The same sign-in can act in either tenant.
	_, err = e.m.MintAssistantAccess(t.Context(), other, assistantCode(t, e, access))
	require.Error(t, err)
}

func TestAssistantWrongSession(t *testing.T) {
	e, access := delegationEnv(t, string(auth.AlarmWrite))
	other := consoleAccess(t, e, agentTenant, agentPerson, e.sidOf(t, agentPerson))
	_, err := e.m.MintAssistantAccess(t.Context(), other, assistantCode(t, e, access))
	require.Error(t, err)
}

func TestAssistantEndedSession(t *testing.T) {
	e, access := delegationEnv(t, string(auth.AlarmWrite))
	code := assistantCode(t, e, access)
	e.m.discardSession(agentPerson, e.claimsOf(t, access).SessionID)
	_, err := e.m.MintAssistantAccess(t.Context(), access, code)
	require.Error(t, err)
}

func TestAssistantExpiredCode(t *testing.T) {
	e, access := delegationEnv(t, string(auth.AlarmWrite))
	code := assistantCode(t, e, access)
	e.m.now = func() time.Time { return time.Now().Add(AuthCodeTTL + time.Second) }
	_, err := e.m.MintAssistantAccess(t.Context(), access, code)
	require.Error(t, err)
}

func TestAssistantCustomerLimited(t *testing.T) {
	e, access := delegationEnv(t, string(auth.AlarmWrite))
	code := assistantCode(t, e, access)
	id, err := e.store.IdentityByEmail(t.Context(), agentPerson)
	require.NoError(t, err)
	require.NoError(t, e.store.SetMembershipScope(t.Context(), &id.Memberships[0], []string{"customer:north"}))
	_, err = e.m.MintAssistantAccess(t.Context(), access, code)
	require.Error(t, err)
	_, err = e.m.ConsentAssistant(t.Context(), access, true)
	require.Error(t, err)
}

func TestAssistantLostWrite(t *testing.T) {
	e, access := delegationEnv(t, string(auth.AlarmWrite))
	code := assistantCode(t, e, access)
	id, err := e.store.IdentityByEmail(t.Context(), agentPerson)
	require.NoError(t, err)
	require.NoError(t, e.store.ReplaceMembershipRoles(t.Context(), &id.Memberships[0], nil))
	_, err = e.m.MintAssistantAccess(t.Context(), access, code)
	require.Error(t, err)
	_, err = e.m.ConsentAssistant(t.Context(), access, true)
	require.Error(t, err)
}

func TestAssistantSwitchOffAtUse(t *testing.T) {
	e, access := delegationEnv(t, string(auth.AlarmWrite))
	code := assistantCode(t, e, access)
	e.m.SetAgentActuation(false)
	_, err := e.m.MintAssistantAccess(t.Context(), access, code)
	require.Error(t, err)
}

func TestAssistantMembershipRemoved(t *testing.T) {
	e, access := delegationEnv(t, string(auth.AlarmWrite))
	code := assistantCode(t, e, access)
	id, err := e.store.IdentityByEmail(t.Context(), agentPerson)
	require.NoError(t, err)
	require.NoError(t, e.store.RemoveMembership(t.Context(), &id.Memberships[0]))
	_, err = e.m.MintAssistantAccess(t.Context(), access, code)
	require.Error(t, err)
}
