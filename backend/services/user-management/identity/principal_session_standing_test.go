// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-user-management/admin"
	"github.com/devicechain-io/dc-user-management/iam"
	nats "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

var standingAuthorities = []auth.Authority{auth.DeviceWrite, auth.EventRead}

// standingMember creates email through the admin Service with an unscoped acme membership
// holding the "standing-reviewers" role (created once per environment).
func (e *sessionEnv) standingMember(t *testing.T, email, password string, authorities ...auth.Authority) {
	t.Helper()
	ctx := context.Background()
	token := "standing-reviewers"
	if len(authorities) > 0 {
		token = "standing-partial"
	} else {
		authorities = standingAuthorities
	}
	e.ensureStandingRole(t, token, authorities)
	_, err := e.admin.CreateIdentity(ctx, admin.CreateIdentityInput{Email: email, Password: password, Enabled: true})
	require.NoError(t, err)
	_, err = e.admin.AddMembership(ctx, email, "acme", []string{token})
	require.NoError(t, err)
}

// ensureStandingRole creates the catalogue tenant role token holding authorities, once.
func (e *sessionEnv) ensureStandingRole(t *testing.T, token string, authorities []auth.Authority) {
	t.Helper()
	ctx := context.Background()
	if roles, err := e.store.CatalogueRolesByScopeTokens(ctx, iam.ScopeTenant, []string{token}); err == nil && len(roles) > 0 {
		return
	}
	held := make([]string, len(authorities))
	for i, a := range authorities {
		held[i] = string(a)
	}
	require.NoError(t, e.store.CreateRole(ctx, &iam.Role{Scope: iam.ScopeTenant, Token: token, Authorities: held}))
}

// accessSid signs email in, enters acme, and returns the sid the ACCESS token carries: the
// value a caller holding that token would pass.
func (e *sessionEnv) accessSid(t *testing.T, email, password string) string {
	t.Helper()
	_, pair := e.login(t, email, password)
	claims, err := e.validator.Validate(pair.AccessToken)
	require.NoError(t, err)
	require.Equal(t, email, claims.Username)
	require.NotEmpty(t, claims.SessionID, "a console tenant access token must name its sign-in")
	return string(claims.SessionID)
}

func (e *sessionEnv) sessionStanding(t *testing.T, sessions ...PrincipalSession) []bool {
	t.Helper()
	got, err := e.m.PrincipalSessionStanding(context.Background(), "acme", sessions, standingAuthorities)
	require.NoError(t, err)
	out := make([]bool, len(got))
	for i, s := range got {
		out[i] = s.Qualifies
	}
	return out
}

func (e *sessionEnv) emailStanding(t *testing.T, email string) bool {
	t.Helper()
	got, err := e.m.PrincipalStanding(context.Background(), "acme", []string{email}, standingAuthorities)
	require.NoError(t, err)
	require.Len(t, got, 1)
	return got[0].Qualifies
}

// 🔴 THE FINDING. An identity is deleted and its email re-created for another qualifying
// member while the old identity's access token is still live. principalStanding resolves the
// email, so it answers for the NEW identity and the old token passes; the sign-in-bound check
// must refuse it. The old sign-in's record is put back after the delete, as a best-effort
// record deletion that failed would leave it, so the refusal rests on the epoch rather than
// on the record's absence.
func TestPrincipalSessionStandingDoesNotResurrectARecreatedEmail(t *testing.T) {
	e := newSessionEnv(t)
	ctx := context.Background()
	e.standingMember(t, "pat@example.com", "pw-1")
	oldSid := e.accessSid(t, "pat@example.com", "pw-1")
	require.Equal(t, []bool{true}, e.sessionStanding(t, PrincipalSession{"pat@example.com", oldSid}),
		"control: before the delete the sign-in qualifies")
	kept, err := e.m.refreshKV.Get(sessionKey(auth.SessionID(oldSid)))
	require.NoError(t, err)

	removed, err := e.admin.DeleteIdentity(ctx, "pat@example.com")
	require.NoError(t, err)
	require.True(t, removed)
	e.standingMember(t, "pat@example.com", "pw-new")
	_, err = e.m.refreshKV.Put(sessionKey(auth.SessionID(oldSid)), kept.Value())
	require.NoError(t, err)

	require.True(t, e.emailStanding(t, "pat@example.com"),
		"principalStanding is bound to the email and is unchanged: it answers for the re-created identity")
	require.Equal(t, []bool{false}, e.sessionStanding(t, PrincipalSession{"pat@example.com", oldSid}),
		"the deleted identity's sign-in passed standing for the re-created one")

	newSid := e.accessSid(t, "pat@example.com", "pw-new")
	require.Equal(t, []bool{true, false}, e.sessionStanding(t,
		PrincipalSession{"pat@example.com", newSid}, PrincipalSession{"pat@example.com", oldSid}),
		"the re-created identity's own sign-in qualifies and the old one still does not")
}

// The same deletion and re-creation with the old sign-in's record GONE, so the refusal rests
// on the missing record alone: the re-created identity exists, is enabled and qualifies, and
// the old sid is still asked under its email.
func TestPrincipalSessionStandingRefusesADeletedIdentitysEndedSignIn(t *testing.T) {
	e := newSessionEnv(t)
	e.standingMember(t, "pat@example.com", "pw-1")
	sid := e.accessSid(t, "pat@example.com", "pw-1")
	_, err := e.admin.DeleteIdentity(context.Background(), "pat@example.com")
	require.NoError(t, err)
	e.standingMember(t, "pat@example.com", "pw-new")
	require.NoError(t, e.m.refreshKV.Delete(sessionKey(auth.SessionID(sid))))
	_, err = e.m.refreshKV.Get(sessionKey(auth.SessionID(sid)))
	require.ErrorIs(t, err, nats.ErrKeyNotFound, "the record must be gone for this test to mean anything")
	require.True(t, e.emailStanding(t, "pat@example.com"), "control: the re-created identity qualifies by email")
	require.Equal(t, []bool{false}, e.sessionStanding(t, PrincipalSession{"pat@example.com", sid}))
}

// 🔴 A SINGLE SIGN-ON THAT REFRESH WOULD REFUSE MUST NOT QUALIFY. Disabling the connection,
// deleting it, unlinking the identity, or the connection ceasing to serve the tenant ends the
// sign-in at its next exchange while its record, the identity's epoch and the membership (with
// a manually assigned role) all remain; the standing must end with it.
func TestPrincipalSessionStandingRefusesAnEndedSingleSignOn(t *testing.T) {
	for name, end := range map[string]func(t *testing.T, e *ssoEnv){
		"none": func(*testing.T, *ssoEnv) {},
		"connection disabled": func(t *testing.T, e *ssoEnv) {
			_, err := e.m.UpdateIdpConnection(context.Background(), "acme-idp", &IdpConnectionUpdateRequest{Enabled: optBool(false)})
			require.NoError(t, err)
		},
		"connection deleted": func(t *testing.T, e *ssoEnv) {
			ok, err := e.m.DeleteIdpConnection(context.Background(), "acme-idp")
			require.NoError(t, err)
			require.True(t, ok)
		},
		"identity unlinked": func(t *testing.T, e *ssoEnv) {
			ok, err := e.m.UnlinkIdentity(context.Background(), linkedEmail, "acme-idp")
			require.NoError(t, err)
			require.True(t, ok)
		},
		// 🔴 A RELINK IS A NEW LINK. The sign-in rested on the link that was removed; linking the
		// identity on the same connection again, to the same external account or another,
		// admits new sign-ins and never revives the ones the unlink ended.
		"identity unlinked then relinked to the same subject": func(t *testing.T, e *ssoEnv) {
			ok, err := e.m.UnlinkIdentity(context.Background(), linkedEmail, "acme-idp")
			require.NoError(t, err)
			require.True(t, ok)
			require.NoError(t, e.m.LinkIdentity(context.Background(), linkedEmail, "acme-idp", "sub-pat"))
		},
		"identity unlinked then relinked to another subject": func(t *testing.T, e *ssoEnv) {
			ok, err := e.m.UnlinkIdentity(context.Background(), linkedEmail, "acme-idp")
			require.NoError(t, err)
			require.True(t, ok)
			require.NoError(t, e.m.LinkIdentity(context.Background(), linkedEmail, "acme-idp", "sub-pat-2"))
		},
		"tenant no longer served": func(t *testing.T, e *ssoEnv) {
			e.seedTenant(t, "other")
			_, err := e.m.SetIdpConnectionTenants(context.Background(), "acme-idp", []string{"other"})
			require.NoError(t, err)
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newSsoEnv(t)
			ctx := context.Background()
			e.ensureStandingRole(t, "standing-reviewers", standingAuthorities)
			e.ssoIdentity(t, linkedEmail, "acme-idp", "sub-pat")
			_, err := e.admin.AddMembership(ctx, linkedEmail, "acme", []string{"standing-reviewers"})
			require.NoError(t, err)
			got, _ := e.signInOK(t, "acme-idp", "sub-pat", linkedEmail)
			pair, err := e.m.SelectTenant(ctx, got.IdentityToken, "acme")
			require.NoError(t, err)
			claims, err := e.validator.Validate(pair.AccessToken)
			require.NoError(t, err)
			sid := string(claims.SessionID)
			require.Equal(t, []bool{true}, e.sessionStanding(t, PrincipalSession{linkedEmail, sid}),
				"control: the single sign-on qualifies before it ends")

			end(t, e)
			_, refreshErr := e.m.Refresh(ctx, pair.RefreshToken)
			want := name == "none"
			require.Equal(t, want, refreshErr == nil, "the premise: refresh refuses exactly when the sign-in ended")
			require.Equal(t, []bool{want}, e.sessionStanding(t, PrincipalSession{linkedEmail, sid}),
				"standing must refuse whenever refresh refuses")
		})
	}
}

func TestPrincipalSessionStanding(t *testing.T) {
	for _, name := range []string{
		"qualifies", "no sid", "malformed sid", "unknown sid", "logged out", "epoch rotated",
		"record without epoch", "another identity's sign-in", "disabled identity", "missing authority",
		"scoped", "another tenant", "tenant now requires single sign-on", "tenant disabled",
	} {
		t.Run(name, func(t *testing.T) {
			e := newSessionEnv(t)
			ctx := context.Background()
			if name == "missing authority" {
				e.standingMember(t, "pat@example.com", "pw-1", auth.DeviceWrite)
			} else {
				e.standingMember(t, "pat@example.com", "pw-1")
			}
			e.standingMember(t, "sam@example.com", "pw-2")
			sid := e.accessSid(t, "pat@example.com", "pw-1")
			principal := "pat@example.com"
			switch name {
			case "no sid":
				sid = ""
			case "malformed sid":
				sid = "{" + sid[:35] + "}"
			case "unknown sid":
				sid = "00000000-0000-4000-8000-000000000000"
			case "logged out":
				_, pair := e.login(t, "pat@example.com", "pw-1")
				claims, err := e.validator.Validate(pair.AccessToken)
				require.NoError(t, err)
				sid = string(claims.SessionID)
				require.NoError(t, e.m.Logout(ctx, pair.RefreshToken))
			case "epoch rotated":
				require.NoError(t, e.db().WithContext(core.WithSystemContext(ctx)).Model(&iam.Identity{}).Where("email = ?", principal).Update("session_epoch", "rotated").Error)
			case "record without epoch":
				entry, err := e.m.refreshKV.Get(sessionKey(auth.SessionID(sid)))
				require.NoError(t, err)
				var rec sessionRecord
				require.NoError(t, json.Unmarshal(entry.Value(), &rec))
				rec.Epoch = ""
				raw, err := json.Marshal(rec)
				require.NoError(t, err)
				_, err = e.m.refreshKV.Put(sessionKey(auth.SessionID(sid)), raw)
				require.NoError(t, err)
			case "another identity's sign-in":
				// sam's own sign-in, presented under pat's name.
				sid = e.accessSid(t, "sam@example.com", "pw-2")
			case "disabled identity":
				require.NoError(t, e.db().WithContext(core.WithSystemContext(ctx)).Model(&iam.Identity{}).Where("email = ?", principal).Update("enabled", false).Error)
			case "scoped":
				require.NoError(t, e.db().WithContext(core.WithSystemContext(ctx)).Model(&iam.Membership{}).Where("tenant_id = ?", "acme").
					Where("identity_id = (SELECT id FROM iam_identities WHERE email = ?)", principal).
					Update("scope", `["customer:one"]`).Error)
			case "tenant now requires single sign-on":
				require.NoError(t, e.db().WithContext(core.WithSystemContext(ctx)).Model(&iam.Tenant{}).Where("token = ?", "acme").Update("sso_enforced", true).Error)
			case "tenant disabled":
				require.NoError(t, e.db().WithContext(core.WithSystemContext(ctx)).Model(&iam.Tenant{}).Where("token = ?", "acme").Update("enabled", false).Error)
			case "another tenant":
				got, err := e.m.PrincipalSessionStanding(ctx, "other", []PrincipalSession{{principal, sid}}, standingAuthorities)
				require.NoError(t, err)
				require.Equal(t, []PrincipalSessionStanding{{Principal: principal, Sid: sid}}, got)
				return
			}
			got, err := e.m.PrincipalSessionStanding(ctx, "acme", []PrincipalSession{{principal, sid}}, standingAuthorities)
			require.NoError(t, err)
			want := PrincipalSessionStanding{Principal: principal, Sid: sid, Qualifies: name == "qualifies"}
			if want.Qualifies {
				// Only a qualifying sign-in names its identity's incarnation.
				want.Incarnation = identityIncarnation(string(e.rowEpoch(t, principal)))
			}
			require.Equal(t, []PrincipalSessionStanding{want}, got)
		})
	}
}

func TestPrincipalSessionStandingAnswersEachPairOnceInOrder(t *testing.T) {
	e := newSessionEnv(t)
	e.standingMember(t, "pat@example.com", "pw-1")
	e.standingMember(t, "sam@example.com", "pw-2")
	pat := e.accessSid(t, "pat@example.com", "pw-1")
	sam := e.accessSid(t, "sam@example.com", "pw-2")
	got, err := e.m.PrincipalSessionStanding(context.Background(), "acme", []PrincipalSession{
		{"sam@example.com", sam}, {"pat@example.com", ""}, {"sam@example.com", sam}, {"pat@example.com", pat}, {"pat@example.com", ""},
	}, standingAuthorities)
	require.NoError(t, err)
	require.Equal(t, []PrincipalSessionStanding{
		{Principal: "sam@example.com", Sid: sam, Qualifies: true, Incarnation: identityIncarnation(string(e.rowEpoch(t, "sam@example.com")))},
		{Principal: "pat@example.com", Sid: ""},
		{Principal: "pat@example.com", Sid: pat, Qualifies: true, Incarnation: identityIncarnation(string(e.rowEpoch(t, "pat@example.com")))},
	}, got)
}

// A store failure aborts the whole answer rather than reading as "does not qualify".
func TestPrincipalSessionStandingStoreErrorAborts(t *testing.T) {
	e := newSessionEnv(t)
	e.standingMember(t, "pat@example.com", "pw-1")
	sid := e.accessSid(t, "pat@example.com", "pw-1")
	repair := e.breakIdentityStore(t)
	defer repair()
	got, err := e.m.PrincipalSessionStanding(context.Background(), "acme",
		[]PrincipalSession{{"pat@example.com", sid}}, standingAuthorities)
	require.Error(t, err)
	require.Nil(t, got)
}

// The same for a failure while applying the sign-in's admission: the tenant cannot be read.
func TestPrincipalSessionStandingAdmissionStoreErrorAborts(t *testing.T) {
	e := newSessionEnv(t)
	e.standingMember(t, "pat@example.com", "pw-1")
	sid := e.accessSid(t, "pat@example.com", "pw-1")
	sqlDB, err := e.db().DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, e.db().Exec("ALTER TABLE iam_tenants RENAME TO iam_tenants_away").Error)
	defer func() { require.NoError(t, e.db().Exec("ALTER TABLE iam_tenants_away RENAME TO iam_tenants").Error) }()
	got, err := e.m.PrincipalSessionStanding(context.Background(), "acme",
		[]PrincipalSession{{"pat@example.com", sid}}, standingAuthorities)
	require.Error(t, err)
	require.Nil(t, got)
}

func TestDiagnosticStandingAfterRoleEdit(t *testing.T) {
	const email = "person@example.invalid"
	ctx := t.Context()
	e, boss := inviteEnv(t)
	e.admin.SetDiagnostics(true)
	e.createMember(t, email, "sample")
	role, err := e.admin.CreateTenantRole(boss, admin.TenantRoleInput{
		Token: "support", Authorities: []string{"*", "diagnostic:read"},
	})
	require.NoError(t, err)
	_, err = e.admin.SetMemberRoles(boss, email, []string{role.Token})
	require.NoError(t, err)
	login := func() *auth.Claims {
		_, pair := e.login(t, email, "sample")
		c, err := e.validator.Validate(pair.AccessToken)
		require.NoError(t, err)
		return c
	}
	require.NotContains(t, login().Authorities, "diagnostic:read")
	e.m.SetDiagnostics(true)
	claims := login()
	require.True(t, claims.HasAuthority(auth.DiagnosticRead))
	require.False(t, claims.HasAuthority(auth.DiagnosticRequest))
	session := PrincipalSession{email, string(claims.SessionID)}
	check := func(want bool, grant auth.Authority) {
		t.Helper()
		rows, err := e.m.PrincipalSessionStanding(ctx, "acme", []PrincipalSession{session}, []auth.Authority{auth.DeviceRead, grant})
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.Equal(t, want, rows[0].Qualifies, grant)
	}
	check(true, auth.DiagnosticRead)
	check(false, auth.DiagnosticRequest)
	e.m.SetDiagnostics(false)
	check(false, auth.DiagnosticRead)
	e.m.SetDiagnostics(true)
	_, err = e.admin.SetMemberScope(boss, email, []admin.ScopeAnchorInput{{Kind: auth.AnchorKindCustomer, Token: "sample"}})
	require.NoError(t, err)
	check(false, auth.DiagnosticRead)
	_, err = e.admin.SetMemberScope(boss, email, nil)
	require.NoError(t, err)
	check(true, auth.DiagnosticRead)

	// A signed token survives a role edit. Its live check must lose the removed
	// literal even when the same role retains full ordinary authority.
	_, err = e.admin.UpdateTenantRole(boss, role.Token, &admin.RoleUpdateRequest{
		Authorities: dcgraphql.OptionalStringListOf([]string{"*", "diagnostic:request"}),
	})
	require.NoError(t, err)
	require.True(t, claims.HasAuthority(auth.DiagnosticRead))
	check(false, auth.DiagnosticRead)
	check(true, auth.DiagnosticRequest)
	session.Sid = ""
	check(false, auth.DiagnosticRequest)
}
