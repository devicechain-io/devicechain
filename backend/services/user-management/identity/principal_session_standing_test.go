// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-user-management/admin"
	"github.com/devicechain-io/dc-user-management/iam"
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
	if roles, err := e.store.CatalogueRolesByScopeTokens(ctx, iam.ScopeTenant, []string{token}); err != nil || len(roles) == 0 {
		held := make([]string, len(authorities))
		for i, a := range authorities {
			held[i] = string(a)
		}
		require.NoError(t, e.store.CreateRole(ctx, &iam.Role{Scope: iam.ScopeTenant, Token: token, Authorities: held}))
	}
	_, err := e.admin.CreateIdentity(ctx, admin.CreateIdentityInput{Email: email, Password: password, Enabled: true})
	require.NoError(t, err)
	_, err = e.admin.AddMembership(ctx, email, "acme", []string{token})
	require.NoError(t, err)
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

// The same deletion with the record gone, as the record store would normally leave it.
func TestPrincipalSessionStandingRefusesADeletedIdentitysSignIn(t *testing.T) {
	e := newSessionEnv(t)
	e.standingMember(t, "pat@example.com", "pw-1")
	sid := e.accessSid(t, "pat@example.com", "pw-1")
	_, err := e.admin.DeleteIdentity(context.Background(), "pat@example.com")
	require.NoError(t, err)
	require.Equal(t, []bool{false}, e.sessionStanding(t, PrincipalSession{"pat@example.com", sid}))
}

func TestPrincipalSessionStanding(t *testing.T) {
	for _, name := range []string{
		"qualifies", "no sid", "malformed sid", "unknown sid", "logged out", "epoch rotated",
		"record without epoch", "another identity's sign-in", "disabled identity", "missing authority",
		"scoped", "another tenant",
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
			case "another tenant":
				got, err := e.m.PrincipalSessionStanding(ctx, "other", []PrincipalSession{{principal, sid}}, standingAuthorities)
				require.NoError(t, err)
				require.Equal(t, []PrincipalSessionStanding{{Principal: principal, Sid: sid}}, got)
				return
			}
			got, err := e.m.PrincipalSessionStanding(ctx, "acme", []PrincipalSession{{principal, sid}}, standingAuthorities)
			require.NoError(t, err)
			require.Equal(t, []PrincipalSessionStanding{{Principal: principal, Sid: sid, Qualifies: name == "qualifies"}}, got)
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
		{Principal: "sam@example.com", Sid: sam, Qualifies: true},
		{Principal: "pat@example.com", Sid: ""},
		{Principal: "pat@example.com", Sid: pat, Qualifies: true},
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
