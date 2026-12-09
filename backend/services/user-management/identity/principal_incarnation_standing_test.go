// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/stretchr/testify/require"
)

// incarnationOf asks for pat's sign-in standing and returns the incarnation it names.
func (e *sessionEnv) incarnationOf(t *testing.T, email, sid string) string {
	t.Helper()
	got, err := e.m.PrincipalSessionStanding(context.Background(), "acme", []PrincipalSession{{email, sid}}, standingAuthorities)
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.True(t, got[0].Qualifies)
	require.NotEmpty(t, got[0].Incarnation, "a qualifying sign-in names the identity's incarnation")
	return got[0].Incarnation
}

func (e *sessionEnv) incarnationStanding(t *testing.T, pairs ...PrincipalIncarnation) []bool {
	t.Helper()
	got, err := e.m.PrincipalIncarnationStanding(context.Background(), "acme", pairs, standingAuthorities)
	require.NoError(t, err)
	out := make([]bool, len(got))
	for i, s := range got {
		out[i] = s.Qualifies
	}
	return out
}

// An approval is bound to the identity that approved, not to the sign-in it used: it outlives
// the approver signing out, but not a delete and re-create of the email, a password reset, a
// disable, or an administrator ending every session — each rotates the identity's incarnation.
func TestPrincipalIncarnationStanding(t *testing.T) {
	for _, name := range []string{
		"qualifies", "signed out", "signed in again", "empty incarnation", "wrong incarnation",
		"email deleted and re-created", "password reset", "disabled", "disabled and re-enabled",
		"sessions revoked", "missing authority", "scoped", "membership disabled", "another tenant",
		"another identity's incarnation",
	} {
		t.Run(name, func(t *testing.T) {
			e := newSessionEnv(t)
			ctx := context.Background()
			e.standingMember(t, "pat@example.com", "pw-1")
			e.standingMember(t, "sam@example.com", "pw-2")
			sid := e.accessSid(t, "pat@example.com", "pw-1")
			inc := e.incarnationOf(t, "pat@example.com", sid)
			principal := "pat@example.com"
			sys := e.db().WithContext(core.WithSystemContext(ctx))
			want := false
			switch name {
			case "qualifies":
				want = true
			case "signed out":
				// The sign-in the approval was made through ends; the approval stands.
				_, pair := e.login(t, principal, "pw-1")
				claims, err := e.validator.Validate(pair.AccessToken)
				require.NoError(t, err)
				approvedThrough := string(claims.SessionID)
				inc = e.incarnationOf(t, principal, approvedThrough)
				require.NoError(t, e.m.Logout(ctx, pair.RefreshToken))
				require.Equal(t, []bool{false}, e.sessionStanding(t, PrincipalSession{principal, approvedThrough}),
					"control: the sign-in itself no longer qualifies")
				want = true
			case "signed in again":
				require.Equal(t, inc, e.incarnationOf(t, principal, e.accessSid(t, principal, "pw-1")),
					"a second sign-in of the same identity names the same incarnation")
				want = true
			case "empty incarnation":
				inc = ""
			case "wrong incarnation":
				inc = inc[:len(inc)-1] + "x"
			case "email deleted and re-created":
				removed, err := e.admin.DeleteIdentity(ctx, principal)
				require.NoError(t, err)
				require.True(t, removed)
				e.standingMember(t, principal, "pw-new")
				require.True(t, e.emailStanding(t, principal), "control: the email qualifies for the new identity")
			case "password reset":
				_, err := e.admin.SetPassword(ctx, principal, "pw-reset")
				require.NoError(t, err)
			case "disabled":
				_, err := e.admin.SetIdentityEnabled(ctx, principal, false)
				require.NoError(t, err)
			case "disabled and re-enabled":
				_, err := e.admin.SetIdentityEnabled(ctx, principal, false)
				require.NoError(t, err)
				_, err = e.admin.SetIdentityEnabled(ctx, principal, true)
				require.NoError(t, err)
			case "sessions revoked":
				_, err := e.m.RevokeSessions(ctx, principal)
				require.NoError(t, err)
			case "missing authority":
				got, err := e.m.PrincipalIncarnationStanding(ctx, "acme", []PrincipalIncarnation{{principal, inc}}, append(standingAuthorities, "tenant:write"))
				require.NoError(t, err)
				require.Equal(t, []PrincipalIncarnationStanding{{Principal: principal, Incarnation: inc}}, got)
				return
			case "scoped":
				require.NoError(t, sys.Model(&iam.Membership{}).Where("tenant_id = ?", "acme").
					Where("identity_id = (SELECT id FROM iam_identities WHERE email = ?)", principal).
					Update("scope", `["customer:one"]`).Error)
			case "membership disabled":
				require.NoError(t, sys.Model(&iam.Membership{}).Where("tenant_id = ?", "acme").
					Where("identity_id = (SELECT id FROM iam_identities WHERE email = ?)", principal).
					Update("enabled", false).Error)
			case "another tenant":
				got, err := e.m.PrincipalIncarnationStanding(ctx, "other", []PrincipalIncarnation{{principal, inc}}, standingAuthorities)
				require.NoError(t, err)
				require.Equal(t, []PrincipalIncarnationStanding{{Principal: principal, Incarnation: inc}}, got)
				return
			case "another identity's incarnation":
				// sam's incarnation, presented under pat's name.
				inc = e.incarnationOf(t, "sam@example.com", e.accessSid(t, "sam@example.com", "pw-2"))
			}
			got, err := e.m.PrincipalIncarnationStanding(ctx, "acme", []PrincipalIncarnation{{principal, inc}}, standingAuthorities)
			require.NoError(t, err)
			require.Equal(t, []PrincipalIncarnationStanding{{Principal: principal, Incarnation: inc, Qualifies: want}}, got)
		})
	}
}

// The incarnation is derived from the epoch, never the epoch itself: the value a caller stores
// cannot be presented as a session epoch.
func TestPrincipalIncarnationIsNotTheEpoch(t *testing.T) {
	e := newSessionEnv(t)
	e.standingMember(t, "pat@example.com", "pw-1")
	inc := e.incarnationOf(t, "pat@example.com", e.accessSid(t, "pat@example.com", "pw-1"))
	id, err := e.store.IdentityByEmail(context.Background(), "pat@example.com")
	require.NoError(t, err)
	require.NotEmpty(t, id.SessionEpoch)
	require.NotContains(t, inc, id.SessionEpoch)
	require.Equal(t, identityIncarnation(id.SessionEpoch), inc)
	require.Empty(t, identityIncarnation(""), "no epoch names no incarnation")
}

// Only a qualifying sign-in names an incarnation.
func TestPrincipalSessionStandingNamesNoIncarnationWhenItDoesNotQualify(t *testing.T) {
	e := newSessionEnv(t)
	e.standingMember(t, "pat@example.com", "pw-1")
	got, err := e.m.PrincipalSessionStanding(context.Background(), "acme",
		[]PrincipalSession{{"pat@example.com", "00000000-0000-4000-8000-000000000000"}}, standingAuthorities)
	require.NoError(t, err)
	require.Equal(t, []PrincipalSessionStanding{{Principal: "pat@example.com", Sid: "00000000-0000-4000-8000-000000000000"}}, got)
}

func TestPrincipalIncarnationStandingAnswersEachPairOnceInOrder(t *testing.T) {
	e := newSessionEnv(t)
	e.standingMember(t, "pat@example.com", "pw-1")
	e.standingMember(t, "sam@example.com", "pw-2")
	pat := e.incarnationOf(t, "pat@example.com", e.accessSid(t, "pat@example.com", "pw-1"))
	sam := e.incarnationOf(t, "sam@example.com", e.accessSid(t, "sam@example.com", "pw-2"))
	require.Equal(t, []bool{true, false, true}, e.incarnationStanding(t,
		PrincipalIncarnation{"sam@example.com", sam}, PrincipalIncarnation{"pat@example.com", ""},
		PrincipalIncarnation{"sam@example.com", sam}, PrincipalIncarnation{"pat@example.com", pat}))
}

// A store failure aborts the whole answer rather than reading as "does not qualify".
func TestPrincipalIncarnationStandingStoreErrorAborts(t *testing.T) {
	e := newSessionEnv(t)
	e.standingMember(t, "pat@example.com", "pw-1")
	inc := e.incarnationOf(t, "pat@example.com", e.accessSid(t, "pat@example.com", "pw-1"))
	repair := e.breakIdentityStore(t)
	defer repair()
	got, err := e.m.PrincipalIncarnationStanding(context.Background(), "acme",
		[]PrincipalIncarnation{{"pat@example.com", inc}}, standingAuthorities)
	require.Error(t, err)
	require.Nil(t, got)
}
