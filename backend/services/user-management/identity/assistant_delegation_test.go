// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-user-management/agentpolicy"
	"github.com/stretchr/testify/require"
)

const assistantBase = "https://console.example.invalid/api"

func assistantPolicy() string {
	return strings.Replace(openPolicyJS, agentClient, auth.ConsoleAssistantClientID, 1)
}

func delegationEnv(t *testing.T, rights ...string) (*agentEnv, string) {
	t.Helper()
	e := newAgentEnv(t, append(rights, string(auth.AIAssistant))...)
	require.NoError(t, e.m.SetTokenAudience(config.TokenAudienceConfiguration{AreaBaseUrl: assistantBase}, nil))
	e.publish(t, assistantPolicy())
	return e, consoleAccess(t, e, agentTenant, agentPerson, e.sidOf(t, agentPerson))
}

func consoleAccess(t *testing.T, e *agentEnv, tenant, email string, sid auth.SessionID) string {
	t.Helper()
	token, err := e.m.issuer.IssueTenantAccess(tenant, email, nil, []string{string(auth.AlarmWrite), string(auth.AIAssistant)}, false, "console", auth.WithSessionID(sid))
	require.NoError(t, err)
	return token.Token
}

func TestAssistantLostRightAtMint(t *testing.T) {
	e, access := delegationEnv(t, string(auth.AlarmWrite))
	ctx := t.Context()
	_, err := e.m.MintAssistantAccess(ctx, access)
	require.NoError(t, err)

	e.replaceProposerRights(t, string(auth.AlarmWrite))
	require.True(t, e.claimsOf(t, access).HasAuthority(auth.AIAssistant))
	token, err := e.m.MintAssistantAccess(ctx, access)
	require.ErrorIs(t, err, auth.ErrForbidden)
	require.Empty(t, token)
}

func (e *agentEnv) replaceProposerRights(t *testing.T, rights ...string) {
	t.Helper()
	id, err := e.store.IdentityByEmail(t.Context(), agentPerson)
	require.NoError(t, err)
	role := id.Memberships[0].TenantRoles[0]
	role.Authorities = rights
	require.NoError(t, e.store.UpdateRole(t.Context(), &role))
}

func TestAssistantWildcardRole(t *testing.T) {
	e, access := delegationEnv(t, string(auth.AlarmWrite))
	e.replaceProposerRights(t, string(auth.AuthorityAll))
	e.seedApprover(t, "boss@example.invalid", "approvers", string(auth.AlarmWrite))
	token, err := e.m.MintAssistantAccess(t.Context(), access)
	require.NoError(t, err)
	c := e.claimsOf(t, token)
	require.Equal(t, []string{string(auth.AlarmPropose)}, c.Authorities)
	d, err := e.m.AgentExecutionDecision(t.Context(), personClaims("boss@example.invalid", string(auth.AlarmWrite)), ExecutionRequest{
		Kind: agentpolicy.KindAlarmAck, TargetCount: 1, ProposerPrincipal: c.Username,
		ProposerClient: c.ClientId, ProposerSid: string(c.SessionID),
	})
	require.NoError(t, err)
	require.Equal(t, agentpolicy.VerdictApprove, d.Verdict, d.Reasons)
}

func TestAssistantAccessLifetime(t *testing.T) {
	for _, tc := range []struct {
		name             string
		configured, want time.Duration
	}{
		{"capped", auth.DefaultAccessTTL, time.Minute},
		{"shorter", 30 * time.Second, 30 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, access := delegationEnv(t, string(auth.AlarmWrite))
			e.m.accessTTL = tc.configured
			e.m.issuer = auth.NewIssuer(sharedMintSigningKey(t), "https://as.example.com", tc.configured, time.Hour)
			token, err := e.m.MintAssistantAccess(t.Context(), access)
			require.NoError(t, err)
			c := e.claimsOf(t, token)
			require.Equal(t, tc.want, c.ExpiresAt.Sub(c.IssuedAt.Time))

			e.publish(t, openPolicyJS)
			pair, err := e.grantAct(t, auth.ScopeActAlarms)
			require.NoError(t, err)
			other := e.claimsOf(t, pair.AccessToken)
			require.Equal(t, tc.configured, other.ExpiresAt.Sub(other.IssuedAt.Time))
		})
	}
}

func TestAssistantDecisionOnlyAlarmAck(t *testing.T) {
	e, access := delegationEnv(t, string(auth.AlarmWrite))
	token, err := e.m.MintAssistantAccess(t.Context(), access)
	require.NoError(t, err)
	c := e.claimsOf(t, token)
	for _, kind := range agentpolicy.Kinds {
		if kind == agentpolicy.KindAlarmAck {
			continue
		}
		t.Run(string(kind), func(t *testing.T) {
			_, err := e.m.AgentActuationDecision(t.Context(), c, agentpolicy.Request{Kind: kind, TargetCount: 1, Client: agentClient})
			require.ErrorIs(t, err, auth.ErrForbidden)
		})
	}
}

func TestAssistantPolicyRoundTrip(t *testing.T) {
	e, access := delegationEnv(t, string(auth.AlarmWrite))
	e.seedApprover(t, "boss@example.invalid", "approvers", string(auth.AlarmWrite))
	token, err := e.m.MintAssistantAccess(t.Context(), access)
	require.NoError(t, err)
	c := e.claimsOf(t, token)
	cfg := config.TokenAudienceConfiguration{AreaBaseUrl: assistantBase, Enforcement: string(config.TokenAudienceEnforce)}
	for _, area := range []string{"device-management", "user-management"} {
		plane, err := auth.NewPlanePolicy(cfg, area, nil)
		require.NoError(t, err)
		require.NoError(t, plane.Admit(c, auth.PlaneGraphQL), area)
	}
	d, err := e.m.AgentActuationDecision(t.Context(), c, agentpolicy.Request{Kind: agentpolicy.KindAlarmAck, TargetCount: 1})
	require.NoError(t, err)
	require.Equal(t, agentpolicy.VerdictApprove, d.Verdict)
}

func TestAssistantProposalOnly(t *testing.T) {
	e, access := delegationEnv(t, string(auth.AlarmWrite), string(auth.CommandWrite))
	ctx := t.Context()
	e.m.codesKV = nil
	token, err := e.m.MintAssistantAccess(ctx, access)
	require.NoError(t, err)
	client, err := e.store.OAuthClientByClientId(ctx, auth.ConsoleAssistantClientID)
	require.NoError(t, err)
	require.True(t, client.IsConfidential())
	require.Empty(t, client.RedirectURIs)
	require.Equal(t, []string{auth.ScopeActAlarms}, client.Scopes)

	c := e.claimsOf(t, token)
	require.Equal(t, agentPerson, c.Username)
	require.Equal(t, agentTenant, c.Tenant)
	require.Equal(t, auth.ConsoleAssistantClientID, c.ClientId)
	require.Equal(t, e.claimsOf(t, access).SessionID, c.SessionID)
	require.Equal(t, auth.ScopeActAlarms, c.Scope)
	require.Equal(t, []string{assistantBase + "/device-management", assistantBase + "/user-management"}, []string(c.Audience))
	require.Equal(t, []string{string(auth.AlarmPropose)}, c.Authorities)
	require.Empty(t, c.ScopeAnchors)
}

func TestOtherAlarmClientKeepsRequestedAudience(t *testing.T) {
	e := newAgentEnv(t, string(auth.AlarmWrite))
	require.NoError(t, e.m.SetTokenAudience(config.TokenAudienceConfiguration{AreaBaseUrl: assistantBase}, nil))
	e.publish(t, openPolicyJS)
	device := []string{assistantBase + "/device-management"}
	pair, err := e.m.mintScopedGrant(t.Context(), agentPerson, e.epochOf(t, agentPerson), e.sidOf(t, agentPerson),
		agentTenant, auth.ScopeActAlarms, auth.ScopeActAlarms, device, agentClient)
	require.NoError(t, err)
	c := e.claimsOf(t, pair.AccessToken)
	require.Equal(t, agentClient, c.ClientId)
	require.Equal(t, []string{assistantBase + "/device-management"}, []string(c.Audience))
}

func TestAssistantRequiresConsole(t *testing.T) {
	e, access := delegationEnv(t, string(auth.AlarmWrite))
	agent, err := e.m.MintAssistantAccess(t.Context(), access)
	require.NoError(t, err)
	_, err = e.m.MintAssistantAccess(t.Context(), agent)
	require.Error(t, err)
	_, err = e.m.MintAssistantAccess(t.Context(), "")
	require.Error(t, err)
}

func TestAssistantEndedSession(t *testing.T) {
	e, access := delegationEnv(t, string(auth.AlarmWrite))
	e.m.discardSession(agentPerson, e.claimsOf(t, access).SessionID)
	_, err := e.m.MintAssistantAccess(t.Context(), access)
	require.Error(t, err)
}

func TestAssistantRevokedEpoch(t *testing.T) {
	e, access := delegationEnv(t, string(auth.AlarmWrite))
	id, err := e.store.IdentityByEmail(t.Context(), agentPerson)
	require.NoError(t, err)
	// A reset rotates the epoch before the sign-in records are swept.
	require.NoError(t, e.store.RotateSessionEpoch(t.Context(), id))
	_, err = e.m.MintAssistantAccess(t.Context(), access)
	require.Error(t, err)
}

func TestAssistantExpiredConsole(t *testing.T) {
	e, access := delegationEnv(t, string(auth.AlarmWrite))
	expiry := e.claimsOf(t, access).ExpiresAt.Time
	e.m.now = func() time.Time { return expiry }
	_, err := e.m.MintAssistantAccess(t.Context(), access)
	require.Error(t, err)
}

func TestAssistantCustomerLimited(t *testing.T) {
	e, access := delegationEnv(t, string(auth.AlarmWrite))
	id, err := e.store.IdentityByEmail(t.Context(), agentPerson)
	require.NoError(t, err)
	require.NoError(t, e.store.SetMembershipScope(t.Context(), &id.Memberships[0], []string{"customer:north"}))
	_, err = e.m.MintAssistantAccess(t.Context(), access)
	require.Error(t, err)
}

func TestAssistantLostWrite(t *testing.T) {
	e, access := delegationEnv(t, string(auth.AlarmWrite))
	id, err := e.store.IdentityByEmail(t.Context(), agentPerson)
	require.NoError(t, err)
	require.NoError(t, e.store.ReplaceMembershipRoles(t.Context(), &id.Memberships[0], nil))
	_, err = e.m.MintAssistantAccess(t.Context(), access)
	require.Error(t, err)
}

func TestAssistantSwitchOffAtUse(t *testing.T) {
	e, access := delegationEnv(t, string(auth.AlarmWrite))
	e.m.SetAgentActuation(false)
	_, err := e.m.MintAssistantAccess(t.Context(), access)
	require.Error(t, err)
}

func TestAssistantMembershipRemoved(t *testing.T) {
	e, access := delegationEnv(t, string(auth.AlarmWrite))
	id, err := e.store.IdentityByEmail(t.Context(), agentPerson)
	require.NoError(t, err)
	require.NoError(t, e.store.RemoveMembership(t.Context(), &id.Memberships[0]))
	_, err = e.m.MintAssistantAccess(t.Context(), access)
	require.Error(t, err)
}
