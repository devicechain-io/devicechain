// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-user-management/admin"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/stretchr/testify/require"
)

// Give the restricted manager the SAME keys, live sessions, registrations
// and valid grants. A refusal cannot depend on empty tables or missing routes.
func TestProviderRejectsInstanceGrants(t *testing.T) {
	ctx := t.Context()
	e := newSessionEnv(t)
	e.createMember(t, "member@example.org", "password")
	token, pair := e.login(t, "member@example.org", "password")
	oauth := e.oauthSession(t, token)
	code, err := e.issueCode(t, token)
	require.NoError(t, err)
	client, err := e.m.ResolveAuthorizeClient(ctx, sessClient, sessRedirect)
	require.NoError(t, err)
	subject, err := e.m.IdentitySubject(token)
	require.NoError(t, err)
	params := AuthorizeParams{
		ResponseType: "code", ClientID: sessClient, RedirectURI: sessRedirect,
		Scope: auth.ScopeReadOnly, CodeChallenge: pkceChallenge(sessVerifier), CodeChallengeMethod: "S256",
	}
	_, err = e.m.ValidateAuthorize(client, params)
	require.NoError(t, err)
	_, err = e.m.IssueServiceToken("automation", []string{"device:read"})
	require.NoError(t, err)

	m := NewProviderManager(nil, e.m.db, nil, nil, 0, 0, "https://provider.example", e.m.credentials)
	m.issuer, m.validator, m.refreshKV, m.codesKV = e.m.issuer, e.m.validator, e.m.refreshKV, e.m.codesKV
	_, err = m.SelectTenant(ctx, token, "acme")
	require.ErrorIs(t, err, errInstanceOnly)
	_, err = m.Refresh(ctx, pair.RefreshToken)
	require.ErrorIs(t, err, errInstanceOnly)
	_, err = m.ValidateAuthorize(client, params)
	require.ErrorIs(t, err, errInstanceOnly)
	_, err = m.IssueAuthorizationCode(ctx, client, params, subject, "acme")
	require.ErrorIs(t, err, errInstanceOnly)
	_, err = m.RedeemAuthorizationCode(ctx, code, sessClient, sessRedirect, sessVerifier, nil)
	require.ErrorIs(t, err, errInstanceOnly)
	_, err = m.RefreshOAuth(ctx, oauth.RefreshToken, "", sessClient, nil)
	require.ErrorIs(t, err, errInstanceOnly)
	_, err = m.ClientCredentials(ctx, ClientCredentialsRequest{ClientID: "client"})
	require.ErrorIs(t, err, errInstanceOnly)
	_, err = m.IssueServiceToken("automation", []string{"device:read"})
	require.ErrorIs(t, err, errInstanceOnly)
	_, err = m.IssueReadinessEvidenceToken("acme", "device-management", "writer")
	require.ErrorIs(t, err, errInstanceOnly)
	_, err = m.AcceptInvitation(ctx, "invite", nil, &token)
	require.ErrorIs(t, err, errInstanceOnly)
	_, err = m.Login(ctx, "member@example.org", "password")
	require.ErrorIs(t, err, ErrInvalidCredentials)

	// The original instance still redeems the same one-use credentials.
	_, err = e.redeem(code)
	require.NoError(t, err)
	_, err = e.refreshOAuth(oauth.RefreshToken)
	require.NoError(t, err)
	_, err = e.m.Refresh(ctx, pair.RefreshToken)
	require.NoError(t, err)
}

func TestProviderTenantlessPassword(t *testing.T) {
	e := newSessionEnv(t)
	ctx := t.Context()
	const email = "person@example.org"
	_, err := e.admin.CreateIdentity(ctx, admin.CreateIdentityInput{Email: email, Password: "secret", Enabled: true})
	require.NoError(t, err)
	migrateProviderTables(t, e.db())
	e.m.providerOnly = true
	login, err := e.m.Login(ctx, email, "secret")
	require.NoError(t, err)
	require.Empty(t, login.Memberships)
	require.False(t, login.Superuser)
	require.NoError(t, e.db().WithContext(core.WithSystemContext(ctx)).Model(&iam.Identity{}).
		Where("email = ?", email).Update("password_from_invitation", true).Error)
	_, err = e.m.Login(ctx, email, "secret")
	require.ErrorIs(t, err, ErrInvalidCredentials)
}
