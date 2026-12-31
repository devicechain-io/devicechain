// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"net/url"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/stretchr/testify/require"
)

// turnIntoSaml makes a WORKING OpenID Connect connection say it is a SAML one, with the
// database's own check held off, so what refuses it is this build's reading of the protocol
// and nothing else about the row.
func (e *ssoEnv) turnIntoSaml(t *testing.T, token string) {
	t.Helper()
	require.NoError(t, e.db().Exec("PRAGMA ignore_check_constraints = ON").Error)
	require.NoError(t, e.db().Exec("UPDATE iam_idp_connections SET protocol = 'saml' WHERE token = ?", token).Error)
}

// Every step of an OpenID Connect sign-in refuses a connection of another protocol, including
// the steps after the one it began at.
func TestAnOidcSignInRefusesASamlConnectionAtEveryStep(t *testing.T) {
	ctx := context.Background()
	begin := func(e *ssoEnv) (*SsoBegin, string, error) {
		verifier, challenge := verifierPair()
		b, err := e.m.BeginSso(ctx, BeginSsoInput{Connection: "acme-idp", ReturnTo: ssoTestReturnTo, CodeChallenge: challenge}, e.source())
		return b, verifier, err
	}
	t.Run("begin", func(t *testing.T) {
		e := newSsoEnv(t)
		_, _, err := begin(e)
		require.NoError(t, err, "the control: it works as an OpenID Connect connection")
		e.turnIntoSaml(t, "acme-idp")
		_, _, err = begin(e)
		require.ErrorIs(t, err, ErrSsoUnavailable)
	})
	t.Run("callback", func(t *testing.T) {
		e := newSsoEnv(t)
		e.linkedPat(t)
		b, _, err := begin(e)
		require.NoError(t, err)
		state, code := e.op.authorize(b.AuthorizationURL, "sub-pat", linkedEmail)
		e.turnIntoSaml(t, "acme-idp")
		l := e.callback(t, "acme-idp", url.Values{"state": {state}, "code": {code}})
		e.refused(t, l, "acme-idp", SsoOutcomeRefusedConnectionUnusable)
		require.Zero(t, e.op.tokenHits.Load(), "the provider's code was redeemed for a refused connection")
	})
	t.Run("redemption", func(t *testing.T) {
		e := newSsoEnv(t)
		e.linkedPat(t)
		l, verifier, _, _ := e.signIn(t, "acme-idp", "sub-pat", linkedEmail)
		require.NotEmpty(t, l.Code)
		e.turnIntoSaml(t, "acme-idp")
		_, err := e.m.CompleteSso(ctx, l.Code, verifier)
		require.ErrorIs(t, err, ErrSsoCodeInvalid)
	})
	t.Run("session", func(t *testing.T) {
		e := newSsoEnv(t)
		e.linkedPat(t)
		auth, _ := e.signInOK(t, "acme-idp", "sub-pat", linkedEmail)
		pair, err := e.m.SelectTenant(ctx, auth.IdentityToken, "acme")
		require.NoError(t, err)
		e.turnIntoSaml(t, "acme-idp")
		_, err = e.m.Refresh(ctx, pair.RefreshToken)
		require.Error(t, err)
	})
	t.Run("membership write", func(t *testing.T) {
		e := newSsoEnv(t)
		e.linkedPat(t)
		conn := e.reloadConn(t, "acme-idp")
		id, err := e.store.IdentityByEmail(ctx, linkedEmail)
		require.NoError(t, err)
		link, err := e.store.IdentityLinkOn(ctx, id.ID, conn.ID)
		require.NoError(t, err)
		_, err = e.store.SyncManagedMembership(ctx, id.ID, "acme", conn.ID, link.ID, nil)
		require.NoError(t, err)
		e.turnIntoSaml(t, "acme-idp")
		_, err = e.store.SyncManagedMembership(ctx, id.ID, "acme", conn.ID, link.ID, nil)
		require.ErrorIs(t, err, iam.ErrConnectionUnusable)
	})
}

// The operations for OpenID Connect connections do not see a SAML one.
func TestOidcAdministrationDoesNotTouchASamlConnection(t *testing.T) {
	e := newSsoEnv(t)
	ctx := context.Background()
	e.m.SetSamlPreview(true)
	// Its entity ID is the OpenID Connect provider's address, so a discovery fetch would work.
	_, err := e.m.CreateSamlConnection(ctx, SamlConnectionInput{Token: "acme-saml", Name: "Acme", Tenant: "acme",
		Metadata: NewSamlIdp(t, e.op.url()).Metadata()})
	require.NoError(t, err)

	list, err := e.m.ListIdpConnections(ctx)
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.Equal(t, "acme-idp", list[0].Connection.Token)
	hits := e.op.discoveryHits.Load()
	for name, call := range map[string]func() error{
		"read": func() error { _, err := e.m.IdpConnection(ctx, "acme-saml"); return err },
		"update": func() error {
			_, err := e.m.UpdateIdpConnection(ctx, "acme-saml", &IdpConnectionUpdateRequest{})
			return err
		},
		"refresh":   func() error { _, err := e.m.RefreshIdpDiscovery(ctx, "acme-saml"); return err },
		"approve":   func() error { _, err := e.m.ApproveIdpDiscovery(ctx, "acme-saml", "x"); return err },
		"tenants":   func() error { _, err := e.m.SetIdpConnectionTenants(ctx, "acme-saml", nil); return err },
		"provision": func() error { _, err := e.m.SetIdpJit(ctx, "acme-saml", true, nil, false); return err },
		"secret":    func() error { return e.m.SetIdpConnectionSecret(ctx, "acme-saml", "s") },
	} {
		require.ErrorIs(t, call(), ErrIdpNotFound, name)
	}
	removed, err := e.m.DeleteIdpConnection(ctx, "acme-saml")
	require.NoError(t, err)
	require.False(t, removed)
	require.Equal(t, hits, e.op.discoveryHits.Load(), "the provider was asked for a discovery document")
	_, err = e.store.IdpConnectionByToken(ctx, "acme-saml")
	require.NoError(t, err)
}

func TestSamlCannotBeConfiguredUntilItIsSwitchedOn(t *testing.T) {
	e := newSsoEnv(t)
	ctx := context.Background()
	idp := NewSamlIdp(t, "https://idp.example/entity")
	first, second := idp.AddCert(t), NewSamlCert(t, nil)
	in := SamlConnectionInput{Token: "acme-saml", Name: "Acme", Tenant: "acme", Metadata: idp.Metadata()}
	adding := func() map[string]error {
		_, create := e.m.CreateSamlConnection(ctx, in)
		_, imported := e.m.ImportSamlMetadata(ctx, "acme-saml", idp.Metadata())
		_, confirm := e.m.ConfirmSamlCertificate(ctx, "acme-saml", first.Fingerprint(), 1)
		_, approve := e.m.ApproveSamlEndpoint(ctx, "acme-saml", idp.SsoURL, 1)
		return map[string]error{"create": create, "import": imported, "confirm": confirm, "approve": approve}
	}
	for name, err := range adding() {
		require.ErrorIs(t, err, ErrSamlOff, name)
	}
	_, err := e.store.IdpConnectionByToken(ctx, "acme-saml")
	require.Error(t, err, "a refused creation left a row")

	e.m.SetSamlPreview(true)
	issuer := e.m.issuerUrl
	e.m.issuerUrl = ""
	for name, err := range adding() {
		require.ErrorIs(t, err, ErrSsoNoPublicIssuer, name)
	}
	e.m.issuerUrl = issuer
	_, err = e.m.CreateSamlConnection(ctx, in)
	require.NoError(t, err)
	// The gate opens the configuration, not a sign-in.
	conn := e.reloadConn(t, "acme-saml")
	require.False(t, conn.Enabled)
	require.False(t, usableConnection(conn))

	// Switched off again, trust can still be withdrawn, and none can be added.
	_, err = e.m.ConfirmSamlCertificate(ctx, "acme-saml", first.Fingerprint(), 1)
	require.NoError(t, err)
	idp.Certs = append(idp.Certs, second)
	e.m.SetSamlPreview(false)
	for name, err := range adding() {
		require.ErrorIs(t, err, ErrSamlOff, name)
	}
	d, err := e.m.RetireSamlCertificate(ctx, "acme-saml", first.Fingerprint())
	require.NoError(t, err)
	require.Equal(t, iam.SamlCertificateRetired, d.Certificates[0].State)
	removed, err := e.m.DeleteSamlConnection(ctx, "acme-saml")
	require.NoError(t, err)
	require.True(t, removed)
}

// A request to link a person, left by an OpenID Connect callback, cannot be approved onto a SAML
// connection: an account is linked there only by its own rules.
func TestALinkRequestIsNotApprovedOnASamlConnection(t *testing.T) {
	e := newSamlEnv(t)
	conn := e.detail().Connection
	request := &iam.SsoLinkRequest{ConnectionID: conn.ID, Subject: "sub", Email: "ada@acme.com"}
	require.NoError(t, e.m.iam.UpsertLinkRequest(e.ctx, request))
	require.NoError(t, e.m.iam.CreateIdentity(e.ctx, &iam.Identity{Email: request.Email, Enabled: true}))
	require.ErrorIs(t, e.m.ApproveSsoLinkRequestFor(e.ctx, request.ID, DispositionConvert, nil), ErrIdpNotOidc)
	_, err := e.m.iam.LinkBySubject(e.ctx, conn.ID, request.Subject)
	require.Error(t, err)
}

// An operator links an account on a SAML connection, by the identifier the provider sends, and
// can take the link away again.
func TestAnOperatorLinksAnAccountOnASamlConnection(t *testing.T) {
	e := newSamlEnv(t)
	e.open()
	e.exec(`UPDATE iam_saml_connections SET allowed_authn_contexts = '["urn:mfa"]'`)
	e.mux.Handle(SamlAcsPattern, SamlAcsHandler(e.m))
	e.ssoIdentity(t, samlPerson, "", "", "acme")

	for name, subject := range map[string]string{
		"nothing": "", "too long": strings.Repeat("a", maxSamlNameID+1), "a space": "person 1", "a line": "person-1\n", "hidden": "person\u200b-1",
	} {
		require.ErrorIs(t, e.m.LinkIdentity(e.ctx, samlPerson, "acme-saml", subject), ErrIdpInvalid, name)
	}
	e.ssoIdentity(t, "op@"+samlTestDomain, "", "", "acme")
	e.grantSuperuser(t, "op@"+samlTestDomain)
	require.ErrorIs(t, e.m.LinkIdentity(e.ctx, "op@"+samlTestDomain, "acme-saml", "person-9"), ErrIdpInvalid)
	e.m.SetSamlPreview(false)
	require.ErrorIs(t, e.m.LinkIdentity(e.ctx, samlPerson, "acme-saml", "person-1"), ErrSamlOff)
	e.m.SetSamlPreview(true)
	require.Equal(t, "link_required", e.post("acme-saml", e.visit().form()).Error)

	require.NoError(t, e.m.LinkIdentity(e.ctx, samlPerson, "acme-saml", "person-1"))
	v := e.visit()
	got, err := e.m.CompleteSso(e.ctx, e.answered(v), v.verifier)
	require.NoError(t, err)
	pair, err := e.m.SelectTenant(e.ctx, got.IdentityToken, "acme")
	require.NoError(t, err)

	// Taking it away is never refused because the Preview is off.
	e.m.SetSamlPreview(false)
	removed, err := e.m.UnlinkIdentity(e.ctx, samlPerson, "acme-saml")
	require.NoError(t, err)
	require.True(t, removed)
	e.m.SetSamlPreview(true)
	_, err = e.m.Refresh(e.ctx, pair.RefreshToken)
	require.ErrorIs(t, err, ErrInvalidToken)
	require.Equal(t, "link_required", e.post("acme-saml", e.visit().form()).Error)
}
