// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-user-management/admin"
)

// MintAssistantAccess authorizes one explicit Console proposal request. Keep
// the access token inside the server. Device management forwards the same
// bearer to user management for the tenant policy decision.
func (m *Manager) MintAssistantAccess(ctx context.Context, consoleToken string) (string, error) {
	c, err := m.validator.Validate(consoleToken)
	policy := m.resourcePolicy()
	if err != nil || m.providerOnly || !m.agentActuation || auth.IsAgentOrigin(c) || c.Email == "" || c.Email != c.Username ||
		c.ScopeAnchors != nil || !c.HasAuthority(auth.AlarmWrite) || policy.deviceAudience == "" || policy.userAudience == "" {
		return "", auth.ErrForbidden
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
	if c.ExpiresAt == nil || !c.ExpiresAt.Time.After(m.clock()) {
		return "", auth.ErrForbidden
	}
	m.mu.RLock()
	issuer := m.issuer
	m.mu.RUnlock()
	audience := []string{policy.deviceAudience, policy.userAudience}
	access, err := mintScopedAccess(issuer, g, audience, auth.ConsoleAssistantClientID, auth.WithMaxTTL(time.Minute))
	if err != nil {
		return "", err
	}
	return access.Token, nil
}

// Ordinary OAuth can still issue an empty grant after a downgrade, and
// act:alarms normally admits scoped members. The assistant requires an
// unrestricted member who still holds both assistant and alarm rights.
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
		if g.anchors.IsScoped() || !holdsAll(g.authorities, []auth.Authority{auth.AIAssistant}) ||
			!slices.Equal(g.accessCapped, []string{string(auth.AlarmPropose)}) {
			return auth.ErrForbidden
		}
		return nil
	})
	return g, err
}
