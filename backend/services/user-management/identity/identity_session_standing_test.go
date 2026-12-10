// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-user-management/admin"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/stretchr/testify/require"
)

// identitySid signs email in and returns the sid its IDENTITY token carries: the value a
// provider that admitted that token would pass.
func (e *sessionEnv) identitySid(t *testing.T, email, password string) string {
	t.Helper()
	ia, err := e.m.Login(context.Background(), email, password)
	require.NoError(t, err)
	claims, err := e.validator.ValidateIdentity(ia.IdentityToken)
	require.NoError(t, err)
	require.NotEmpty(t, claims.SessionID, "an identity token must name its sign-in")
	return string(claims.SessionID)
}

func (e *sessionEnv) plainIdentity(t *testing.T, email, password string) {
	t.Helper()
	_, err := e.admin.CreateIdentity(context.Background(), admin.CreateIdentityInput{Email: email, Password: password, Enabled: true})
	require.NoError(t, err)
}

func TestIdentitySessionStanding(t *testing.T) {
	for _, name := range []string{
		"qualifies", "no sid", "malformed sid", "unknown sid", "logged out", "epoch rotated",
		"record without epoch", "another identity's sign-in", "disabled identity", "deleted identity",
		"deleted and re-created", "principal respelled",
	} {
		t.Run(name, func(t *testing.T) {
			e := newSessionEnv(t)
			ctx := context.Background()
			// No membership anywhere: the identity plane asks about none.
			e.plainIdentity(t, "pat@example.com", "pw-1")
			e.plainIdentity(t, "sam@example.com", "pw-2")
			sid := e.identitySid(t, "pat@example.com", "pw-1")
			principal := "pat@example.com"
			sys := core.WithSystemContext(ctx)
			switch name {
			case "no sid":
				sid = ""
			case "malformed sid":
				// Parseable as a UUID, but not the canonical form a sid is stored under.
				sid = "{" + sid + "}"
			case "unknown sid":
				sid = "00000000-0000-4000-8000-000000000000"
			case "logged out":
				// A sign-out is a refresh token's, so this sign-in enters a tenant first.
				e.ensureStandingRole(t, "standing-reviewers", standingAuthorities)
				_, err := e.admin.AddMembership(ctx, principal, "acme", []string{"standing-reviewers"})
				require.NoError(t, err)
				_, pair := e.login(t, "pat@example.com", "pw-1")
				claims, err := e.validator.Validate(pair.AccessToken)
				require.NoError(t, err)
				sid = string(claims.SessionID)
				require.NoError(t, e.m.Logout(ctx, pair.RefreshToken))
			case "epoch rotated":
				require.NoError(t, e.db().WithContext(sys).Model(&iam.Identity{}).Where("email = ?", principal).Update("session_epoch", "rotated").Error)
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
				sid = e.identitySid(t, "sam@example.com", "pw-2")
			case "disabled identity":
				require.NoError(t, e.db().WithContext(sys).Model(&iam.Identity{}).Where("email = ?", principal).Update("enabled", false).Error)
			case "deleted identity":
				removed, err := e.admin.DeleteIdentity(ctx, principal)
				require.NoError(t, err)
				require.True(t, removed)
			case "deleted and re-created":
				// The old sign-in's record is put back after the delete, so the refusal rests
				// on the epoch, not on the record's absence.
				kept, err := e.m.refreshKV.Get(sessionKey(auth.SessionID(sid)))
				require.NoError(t, err)
				removed, err := e.admin.DeleteIdentity(ctx, principal)
				require.NoError(t, err)
				require.True(t, removed)
				e.plainIdentity(t, principal, "pw-new")
				_, err = e.m.refreshKV.Put(sessionKey(auth.SessionID(sid)), kept.Value())
				require.NoError(t, err)
			case "principal respelled":
				principal = strings.ToUpper(principal)
			}
			got, err := e.m.IdentitySessionStanding(ctx, []IdentitySession{{principal, sid}})
			require.NoError(t, err)
			want := IdentitySessionStanding{Principal: principal, Sid: sid, Qualifies: name == "qualifies"}
			if want.Qualifies {
				want.Incarnation = identityIncarnation(string(e.rowEpoch(t, principal)))
				require.NotEmpty(t, want.Incarnation)
			}
			require.Equal(t, []IdentitySessionStanding{want}, got)
		})
	}
}

// A single sign-on that has ended on its connection does not stand, though its record and the
// identity's epoch remain.
func TestIdentitySessionStandingRefusesAnEndedSingleSignOn(t *testing.T) {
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
	} {
		t.Run(name, func(t *testing.T) {
			e := newSsoEnv(t)
			e.ssoIdentity(t, linkedEmail, "acme-idp", "sub-pat")
			got, _ := e.signInOK(t, "acme-idp", "sub-pat", linkedEmail)
			claims, err := e.validator.ValidateIdentity(got.IdentityToken)
			require.NoError(t, err)
			sid := string(claims.SessionID)
			end(t, e)
			answer, err := e.m.IdentitySessionStanding(context.Background(), []IdentitySession{{linkedEmail, sid}})
			require.NoError(t, err)
			require.Len(t, answer, 1)
			require.Equal(t, name == "none", answer[0].Qualifies)
		})
	}
}

func TestIdentitySessionStandingAnswersEachPairOnceInOrder(t *testing.T) {
	e := newSessionEnv(t)
	e.plainIdentity(t, "pat@example.com", "pw-1")
	e.plainIdentity(t, "sam@example.com", "pw-2")
	pat := e.identitySid(t, "pat@example.com", "pw-1")
	sam := e.identitySid(t, "sam@example.com", "pw-2")
	got, err := e.m.IdentitySessionStanding(context.Background(), []IdentitySession{
		{"sam@example.com", sam}, {"pat@example.com", ""}, {"sam@example.com", sam}, {"pat@example.com", pat}, {"pat@example.com", ""},
	})
	require.NoError(t, err)
	require.Equal(t, []IdentitySessionStanding{
		{Principal: "sam@example.com", Sid: sam, Qualifies: true, Incarnation: identityIncarnation(string(e.rowEpoch(t, "sam@example.com")))},
		{Principal: "pat@example.com", Sid: ""},
		{Principal: "pat@example.com", Sid: pat, Qualifies: true, Incarnation: identityIncarnation(string(e.rowEpoch(t, "pat@example.com")))},
	}, got)
}

// A store failure aborts the whole answer rather than reading as "does not qualify".
func TestIdentitySessionStandingStoreErrorAborts(t *testing.T) {
	e := newSessionEnv(t)
	e.plainIdentity(t, "pat@example.com", "pw-1")
	sid := e.identitySid(t, "pat@example.com", "pw-1")
	repair := e.breakIdentityStore(t)
	defer repair()
	got, err := e.m.IdentitySessionStanding(context.Background(), []IdentitySession{{"pat@example.com", sid}})
	require.Error(t, err)
	require.Nil(t, got)
}

// A sid not in canonical form is refused before any store is read: with the database closed,
// the braced and URN spellings of a live sid still answer "does not qualify" without an error,
// while the canonical spelling reaches the closed store and fails.
func TestIdentitySessionStandingReadsNoStoreForANonCanonicalSid(t *testing.T) {
	e := newSessionEnv(t)
	e.plainIdentity(t, "pat@example.com", "pw-1")
	sid := e.identitySid(t, "pat@example.com", "pw-1")
	sqlDB, err := e.db().DB()
	require.NoError(t, err)
	require.NoError(t, sqlDB.Close())
	for _, spelled := range []string{"{" + sid + "}", "urn:uuid:" + sid} {
		got, err := e.m.IdentitySessionStanding(context.Background(), []IdentitySession{{"pat@example.com", spelled}})
		require.NoError(t, err, spelled)
		require.Equal(t, []IdentitySessionStanding{{Principal: "pat@example.com", Sid: spelled}}, got)
	}
	_, err = e.m.IdentitySessionStanding(context.Background(), []IdentitySession{{"pat@example.com", sid}})
	require.Error(t, err, "the control: a canonical sid reads the closed store")
}
