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

// A domain sends its people to the connection and lets none of them in. It belongs to one
// connection, whatever protocol that speaks.
func TestASamlDomainOnlyShowsTheWay(t *testing.T) {
	e := newOpenSamlEnv(t)
	domains := func() (out []string) {
		all, err := e.m.SamlDomains(e.ctx, e.detail().Connection.ID)
		require.NoError(t, err)
		for _, d := range all {
			out = append(out, d.Domain)
		}
		return out
	}
	e.ssoIdentity(t, "zoe@crew.example", "", "", "acme")
	_, _, err := e.begin(BeginSsoInput{Email: "zoe@crew.example"})
	require.NoError(t, err)
	require.Empty(t, e.begun(), "nobody speaks for the domain yet")
	_, err = e.m.AddSamlDomain(e.ctx, "acme-saml", " Crew.Example ")
	require.NoError(t, err)
	require.Equal(t, []string{"crew.example", samlTestDomain}, domains())
	b, _, err := e.begin(BeginSsoInput{Email: "zoe@crew.example"})
	require.NoError(t, err)
	v := e.arrive(b.AuthorizationURL)
	v.answer.assertion = []string{">person-1<", ">zoe<", "ada@acme.com", "zoe@crew.example"}
	require.Equal(t, "link_required", e.post("acme-saml", v.form()).Error)

	_, err = e.m.AddSamlDomain(e.ctx, "acme-saml", "gmail.com")
	require.ErrorIs(t, err, ErrDomainFreemail)
	_, err = e.m.AddIdpDomain(e.ctx, "acme-idp", "taken.example")
	require.NoError(t, err)
	_, err = e.m.AddSamlDomain(e.ctx, "acme-saml", "taken.example")
	require.ErrorIs(t, err, iam.ErrDomainTaken)
	_, err = e.m.AddIdpDomain(e.ctx, "acme-idp", "crew.example")
	require.ErrorIs(t, err, iam.ErrDomainTaken)
	_, err = e.m.AddIdpDomain(e.ctx, "acme-saml", "other.example")
	require.ErrorIs(t, err, ErrIdpNotOidc)
	_, err = e.m.AddSamlDomain(e.ctx, "acme-idp", "other.example")
	require.ErrorIs(t, err, ErrIdpNotFound)
	_, err = e.m.RemoveSamlDomain(e.ctx, "acme-idp", "taken.example")
	require.ErrorIs(t, err, ErrIdpNotFound)

	e.m.SetSamlPreview(false)
	_, err = e.m.AddSamlDomain(e.ctx, "acme-saml", "other.example")
	require.ErrorIs(t, err, ErrSamlOff)
	for range 2 {
		_, err = e.m.RemoveSamlDomain(e.ctx, "acme-saml", "CREW.example")
		require.NoError(t, err)
	}
	require.Equal(t, []string{samlTestDomain}, domains())
}

// The roles of the directory's groups are set for the one tenant the connection serves.
func TestSamlRoleMappingsAreForItsOwnTenant(t *testing.T) {
	e := newSamlEnv(t)
	require.NoError(t, e.store.EnsureRole(e.ctx, iam.ScopeTenant, "crew", "crew", []string{"device:read"}))
	require.NoError(t, e.store.EnsureRole(e.ctx, iam.ScopeTenant, "owner", "owner", []string{"*"}))
	require.NoError(t, e.store.EnsureRole(e.ctx, iam.ScopeSystem, "ops-system", "ops-system", []string{"user:read"}))
	list := func() []IdpRoleMappingDetail {
		out, err := e.m.SamlRoleMappings(e.ctx, e.detail().Connection.ID)
		require.NoError(t, err)
		return out
	}
	set := func(ack bool, mappings ...RoleMappingInput) error {
		_, err := e.m.SetSamlRoleMappings(e.ctx, "acme-saml", mappings, asInput(list()), ack)
		return err
	}
	require.NoError(t, set(false, RoleMappingInput{Group: "Ops", Role: "crew"}))
	want := []IdpRoleMappingDetail{{Tenant: "acme", Group: "Ops", Role: "crew"}}
	require.Equal(t, want, list())
	require.ErrorIs(t, set(false, RoleMappingInput{Group: "Ops", Role: "owner"}), ErrFullAuthorityNotAcknowledged)
	require.ErrorIs(t, set(true, RoleMappingInput{Group: "Ops", Role: "ops-system"}), ErrIdpInvalid)
	require.ErrorIs(t, set(true, RoleMappingInput{Group: " ", Role: "crew"}), ErrIdpInvalid)
	require.Equal(t, want, list(), "a refused change was kept")
	_, stale := e.m.SetSamlRoleMappings(e.ctx, "acme-saml", nil, nil, true)
	require.ErrorIs(t, stale, iam.ErrRoleMappingsStale)
	require.Equal(t, want, list(), "a list nobody read was replaced")
	_, err := e.m.SetSamlRoleMappings(e.ctx, "acme-idp", nil, nil, false)
	require.ErrorIs(t, err, ErrIdpNotFound)
	_, err = e.m.SetIdpRoleMappings(e.ctx, "acme-saml", "acme", nil, nil, false)
	require.ErrorIs(t, err, ErrIdpNotOidc)
	e.m.SetSamlPreview(false)
	require.ErrorIs(t, set(false), ErrSamlOff)
	e.m.SetSamlPreview(true)
	require.NoError(t, set(true, RoleMappingInput{Group: "Ops", Role: "owner"}))
	require.True(t, list()[0].FullAuthority)
	require.NoError(t, set(false))
	require.Empty(t, list())
}

func asInput(in []IdpRoleMappingDetail) []RoleMappingInput {
	out := make([]RoleMappingInput, 0, len(in))
	for _, m := range in {
		out = append(out, RoleMappingInput{Group: m.Group, Role: m.Role})
	}
	return out
}
