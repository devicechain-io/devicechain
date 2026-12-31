// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"slices"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-user-management/admin"
)

// A separate kind keeps this exchange out of /token. Both ends are inside
// user-management. There is no browser redirect or public code recipient.
const assistantCodeKind = "console-assistant"

// ConsentAssistant records one explicit grant. The Console backend must keep
// the returned handle server-side and supply the signed tenant access token
// from the consenting request. The client, resource and scope are fixed here.
func (m *Manager) ConsentAssistant(ctx context.Context, consoleToken string, consent bool) (string, error) {
	if !consent {
		return "", auth.ErrForbidden
	}
	c, err := m.assistantConsole(consoleToken)
	if err != nil {
		return "", err
	}
	// Console access tokens carry sid. Only the live sign-in supplies its epoch.
	rec, err := m.loadSession(c.SessionID, c.Email)
	if err != nil {
		return "", err
	}
	if err := admin.EnsureConsoleAssistantClient(ctx, m.iam); err != nil {
		return "", err
	}
	g, err := m.assistantGrant(ctx, c, auth.SessionEpoch(rec.Epoch))
	if err != nil {
		return "", err
	}
	code, err := newAuthorizationCode()
	if err != nil {
		return "", err
	}
	err = m.saveCode(code, AuthorizationCode{
		Kind: assistantCodeKind, ClientId: auth.ConsoleAssistantClientID,
		Email: g.email, Tenant: g.tenant, SessionID: g.sid, SessionEpoch: g.epoch,
		Scope: g.accessScope, Audience: []string{m.resourcePolicy().deviceAudience},
		ExpiresAt: m.clock().Add(AuthCodeTTL).Unix(),
	})
	if err != nil {
		return "", err
	}
	return code, nil
}

// MintAssistantAccess consumes a consent code, including on a failed binding or
// revoked grant. Only the trusted proposal caller may receive the access token.
func (m *Manager) MintAssistantAccess(ctx context.Context, consoleToken, code string) (string, error) {
	c, err := m.assistantConsole(consoleToken)
	if err != nil {
		return "", err
	}
	rec, err := m.claimStoredCode(assistantCodeKind, code)
	if err != nil {
		return "", err
	}
	if rec.ClientId != auth.ConsoleAssistantClientID || rec.Scope != auth.ScopeActAlarms ||
		rec.Email != c.Email || rec.Tenant != c.Tenant || !auth.SameSession(rec.SessionID, c.SessionID) ||
		!slices.Equal(rec.Audience, []string{m.resourcePolicy().deviceAudience}) {
		return "", auth.ErrForbidden
	}
	g, err := m.assistantGrant(ctx, c, rec.SessionEpoch)
	if err != nil {
		return "", err
	}
	if m.clock().Unix() >= rec.ExpiresAt || !c.ExpiresAt.Time.After(m.clock()) {
		return "", auth.ErrForbidden
	}
	m.mu.RLock()
	issuer := m.issuer
	m.mu.RUnlock()
	access, err := mintScopedAccess(issuer, g, rec.Audience, auth.ConsoleAssistantClientID)
	if err != nil {
		return "", err
	}
	return access.Token, nil
}

func (m *Manager) assistantConsole(token string) (*auth.Claims, error) {
	c, err := m.validator.Validate(token)
	if err != nil || m.providerOnly || !m.agentActuation || auth.IsAgentOrigin(c) || c.Email == "" || c.Email != c.Username ||
		c.ScopeAnchors != nil || !c.HasAuthority(auth.AlarmWrite) || m.resourcePolicy().deviceAudience == "" {
		return nil, auth.ErrForbidden
	}
	return c, nil
}

// Recheck the same grant at consent and use. Ordinary OAuth can still issue an
// empty grant after a downgrade, and act:alarms normally admits scoped members.
func (m *Manager) assistantGrant(ctx context.Context, c *auth.Claims, epoch auth.SessionEpoch) (scopedGrant, error) {
	var g scopedGrant
	err := m.iam.ReadSnapshot(ctx, func(ctx context.Context) error {
		if err := m.admitRefreshTenant(ctx, c); err != nil {
			return err
		}
		var denial *oauthError
		g, denial = m.resolveScopedGrant(ctx, c.Email, epoch, c.SessionID, c.Tenant,
			auth.ScopeActAlarms, auth.ScopeActAlarms, auth.ConsoleAssistantClientID)
		if denial != nil {
			return denial
		}
		if g.anchors.IsScoped() || !slices.Equal(g.accessCapped, []string{string(auth.AlarmPropose)}) {
			return auth.ErrForbidden
		}
		return nil
	})
	return g, err
}
