// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"strings"
	"testing"

	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/stretchr/testify/require"
)

func (e *samlEnv) accept(contexts ...string) error {
	_, err := e.m.SetSamlAuthnContexts(e.ctx, "acme-saml", contexts, e.revision())
	return err
}

func (e *samlEnv) enable() error {
	_, err := e.m.EnableSamlConnection(e.ctx, "acme-saml", e.revision())
	return err
}

func (e *samlEnv) disable() error {
	_, err := e.m.DisableSamlConnection(e.ctx, "acme-saml")
	return err
}

// A connection is switched on only when everything it takes to sign in was decided, and by
// somebody who saw the last of it.
func TestASamlConnectionIsSwitchedOnOnlyWhenItIsReady(t *testing.T) {
	e := newSamlEnv(t)
	require.ErrorIs(t, e.enable(), iam.ErrSamlNotReady, "nothing decided")
	e.approve()
	require.NoError(t, e.accept("urn:mfa"))
	require.ErrorIs(t, e.enable(), iam.ErrSamlNotReady, "no certificate")
	require.NoError(t, e.confirm(e.idp.Certs[0]))
	e.exec(`UPDATE iam_saml_connections SET allowed_authn_contexts = '[]'`)
	require.ErrorIs(t, e.enable(), iam.ErrSamlNotReady, "no way of authenticating")

	for name, contexts := range map[string][]string{
		"none": {}, "an empty one": {"urn:mfa", ""}, "a space": {"urn: mfa"}, "too long": {strings.Repeat("u", maxSamlAuthnContext+1)},
		"too many": strings.Split("a b c d e f g h i j k l m n o p q", " "),
	} {
		require.ErrorIs(t, e.accept(contexts...), ErrIdpInvalid, name)
	}
	before := e.revision()
	require.NoError(t, e.accept("urn:mfa", "urn:key", "urn:mfa"))
	require.Equal(t, []string{"urn:mfa", "urn:key"}, e.detail().Settings.AllowedAuthnContexts)
	require.Equal(t, before+1, e.revision())
	require.NoError(t, e.accept("urn:mfa", "urn:key"))
	require.Equal(t, before+1, e.revision(), "nothing changed")

	// Decided about a state that is not the present one.
	_, err := e.m.EnableSamlConnection(e.ctx, "acme-saml", before)
	require.ErrorIs(t, err, iam.ErrSamlStale)
	_, err = e.m.SetSamlAuthnContexts(e.ctx, "acme-saml", []string{"urn:password"}, before)
	require.ErrorIs(t, err, iam.ErrSamlStale)
	_, _, err = e.begin(BeginSsoInput{Connection: "acme-saml"})
	require.ErrorIs(t, err, ErrSsoUnavailable)

	require.NoError(t, e.enable())
	require.True(t, e.detail().Settings.Enabled)
	require.False(t, e.reloadConn(t, "acme-saml").Enabled, "the switch an earlier pod reads stays off")
	_, _, err = e.begin(BeginSsoInput{Connection: "acme-saml"})
	require.NoError(t, err)

	// With the Preview off nothing is added, and the connection can still be switched off.
	e.m.SetSamlPreview(false)
	require.ErrorIs(t, e.enable(), ErrSamlOff)
	require.ErrorIs(t, e.accept("urn:x"), ErrSamlOff)
	require.NoError(t, e.disable())
	require.False(t, e.detail().Settings.Enabled)
	_, err = e.m.EnableSamlConnection(e.ctx, "acme-idp", 1)
	require.ErrorIs(t, err, ErrSamlOff)
	e.m.SetSamlPreview(true)
	_, err = e.m.EnableSamlConnection(e.ctx, "acme-idp", 1)
	require.ErrorIs(t, err, ErrIdpNotFound)
	_, err = e.m.DisableSamlConnection(e.ctx, "acme-idp")
	require.ErrorIs(t, err, ErrIdpNotFound)
}

// Accepting fewer ways of authenticating is asked at the next sign-in. Switching off ends
// everything.
func TestNarrowingTheAuthnContextsKeepsSessionsAndSwitchingOffEndsThem(t *testing.T) {
	e := newOpenSamlEnv(t)
	v := e.visit()
	got, err := e.m.CompleteSso(e.ctx, e.answered(v), v.verifier)
	require.NoError(t, err)
	pair, err := e.m.SelectTenant(e.ctx, got.IdentityToken, "acme")
	require.NoError(t, err)

	require.NoError(t, e.accept("urn:key"))
	require.Equal(t, "refused", e.post("acme-saml", e.visit().form()).Error)
	require.Equal(t, 1, e.metrics.count("acme-saml", SsoOutcomeRefusedRequiredClaim))
	pair, err = e.m.Refresh(e.ctx, pair.RefreshToken)
	require.NoError(t, err)

	require.NoError(t, e.disable())
	_, err = e.m.Refresh(e.ctx, pair.RefreshToken)
	require.ErrorIs(t, err, ErrInvalidToken)
}

// A SAML connection counts as a way in exactly while people can sign in through it.
func TestTheLastWayInIsNotTakenAwayFromASamlTenant(t *testing.T) {
	e := newOpenSamlEnv(t)
	enforce := func(on bool) error { _, err := e.m.SetTenantSsoEnforced(e.ctx, "acme", on); return err }
	stop := func(connection string) error {
		_, err := e.m.UpdateIdpConnection(e.ctx, connection, &IdpConnectionUpdateRequest{Enabled: optBool(false)})
		return err
	}
	remove := func() error { _, err := e.m.DeleteSamlConnection(e.ctx, "acme-saml"); return err }
	clear := func() error { _, err := e.m.ClearPassword(e.ctx, samlPerson); return err }

	// Beside the OpenID Connect connection either can go, and then not the other.
	require.NoError(t, enforce(true))
	require.NoError(t, e.disable())
	require.ErrorIs(t, stop("acme-idp"), ErrSsoEnforcedTenantStranded)
	require.ErrorIs(t, clear(), ErrClearPasswordNoOtherWayIn)
	require.NoError(t, e.enable())
	require.NoError(t, stop("acme-idp"))
	require.ErrorIs(t, e.disable(), ErrSsoEnforcedTenantStranded)
	require.True(t, e.detail().Settings.Enabled)
	require.ErrorIs(t, remove(), ErrSsoEnforcedTenantStranded)

	// The requirement itself asks for a way in that is one.
	require.NoError(t, enforce(false))
	require.NoError(t, enforce(true))
	require.NoError(t, enforce(false))
	e.m.SetSamlPreview(false)
	require.ErrorIs(t, enforce(true), ErrSsoEnforceNoConnection)
	require.ErrorIs(t, clear(), ErrClearPasswordNoOtherWayIn)
	e.m.SetSamlPreview(true)
	require.NoError(t, clear())

	// Trust can be withdrawn all the same, and then nobody depends on the connection.
	require.NoError(t, enforce(true))
	e.retire(e.idp.Certs[0])
	require.NoError(t, e.disable())
	require.NoError(t, enforce(false))
	require.ErrorIs(t, enforce(true), ErrSsoEnforceNoConnection)
	require.NoError(t, remove())
}
