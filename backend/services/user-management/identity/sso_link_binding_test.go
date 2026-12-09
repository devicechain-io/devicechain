// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"encoding/json"
	"net/url"
	"sync/atomic"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-user-management/admin"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

// relinkDuringCallback unlinks linkedEmail and links it again to newSub the moment the
// callback asks the identity link table its Nth question, so the test lands inside the
// window between the callback resolving the external subject and minting its login code.
func (e *ssoEnv) relinkDuringCallback(t *testing.T, nth int32, newSub string) *atomic.Bool {
	t.Helper()
	var seen atomic.Int32
	fired := &atomic.Bool{}
	armed := &atomic.Bool{}
	armed.Store(true)
	t.Cleanup(func() { armed.Store(false) })
	require.NoError(t, e.db().Callback().Query().Before("gorm:query").Register("test:relink-during-callback", func(db *gorm.DB) {
		if !armed.Load() || db.Statement.Table != "iam_identity_links" || fired.Load() {
			return
		}
		if seen.Add(1) != nth {
			return
		}
		fired.Store(true)
		ctx := context.Background()
		ok, err := e.m.UnlinkIdentity(ctx, linkedEmail, "acme-idp")
		require.NoError(t, err)
		require.True(t, ok)
		require.NoError(t, e.m.LinkIdentity(ctx, linkedEmail, "acme-idp", newSub))
	}))
	return fired
}

// An unlink and relink to ANOTHER external account while a callback is in flight does not
// hand the old account's sign-in the new link: the login code is bound to the link of the
// subject the provider vouched for, read by that subject, not to whatever link the identity
// holds on the connection by the time the code is minted.
func TestCallbackBindsTheLinkOfTheSubjectThatSignedIn(t *testing.T) {
	// Control: the same sign-in, with nothing in between, completes.
	t.Run("control", func(t *testing.T) {
		e := newSsoEnv(t)
		e.linkedPat(t)
		e.signInOK(t, "acme-idp", "sub-pat", linkedEmail)
	})
	t.Run("relinked to another account mid-callback", func(t *testing.T) {
		e := newSsoEnv(t)
		e.linkedPat(t)
		// The first link question is the callback resolving sub-pat; the relink lands
		// right before the second, the one that names the link the code records.
		fired := e.relinkDuringCallback(t, 2, "sub-new")
		l, verifier, _, _ := e.signIn(t, "acme-idp", "sub-pat", linkedEmail)
		require.True(t, fired.Load(), "the relink never ran inside the callback")
		if l.Code != "" {
			_, err := e.m.CompleteSso(context.Background(), l.Code, verifier)
			require.ErrorIs(t, err, ErrSsoCodeInvalid, "the unlinked account signed in on its replacement's link")
		}
		e.refused(t, l, "acme-idp", SsoOutcomeRefusedLinkRequired)
	})
}

// stripLinkID rewrites a stored JSON record without its link_id, as the previous release
// writes it during a rolling upgrade.
func stripLinkID(t *testing.T, raw []byte) []byte {
	t.Helper()
	var fields map[string]any
	require.NoError(t, json.Unmarshal(raw, &fields))
	require.NotZero(t, fields["link_id"], "a new record carries the link it rests on")
	delete(fields, "link_id")
	out, err := json.Marshal(fields)
	require.NoError(t, err)
	return out
}

// A single sign-on recorded by the previous release (no link id) is held to the connection
// check its build made, but a link created AFTER the sign-in began cannot be the one it rested
// on: an unlink and relink ends it as it ends a new record.
func TestSsoSessionWithoutLinkIDIsEndedByARelink(t *testing.T) {
	for name, relinkTo := range map[string]string{"same account": "sub-pat", "another account": "sub-new"} {
		t.Run(name, func(t *testing.T) {
			e := newSsoEnv(t)
			ctx := context.Background()
			e.linkedPat(t)
			got, _ := e.signInOK(t, "acme-idp", "sub-pat", linkedEmail)
			pair, err := e.m.SelectTenant(ctx, got.IdentityToken, "acme")
			require.NoError(t, err)
			claims, err := e.validator.Validate(pair.AccessToken)
			require.NoError(t, err)
			key := sessionKey(claims.SessionID)
			entry, err := e.m.refreshKV.Get(key)
			require.NoError(t, err)
			_, err = e.m.refreshKV.Put(key, stripLinkID(t, entry.Value()))
			require.NoError(t, err)

			pair, err = e.m.Refresh(ctx, pair.RefreshToken)
			require.NoError(t, err, "control: the older build's record is admitted on the link it signed in through")

			ok, err := e.m.UnlinkIdentity(ctx, linkedEmail, "acme-idp")
			require.NoError(t, err)
			require.True(t, ok)
			require.NoError(t, e.m.LinkIdentity(ctx, linkedEmail, "acme-idp", relinkTo))
			_, err = e.m.Refresh(ctx, pair.RefreshToken)
			require.ErrorIs(t, err, ErrInvalidToken, "a relink revived an older build's single sign-on")
			_, err = e.m.SelectTenant(ctx, got.IdentityToken, "acme")
			require.ErrorIs(t, err, ErrInvalidToken)
		})
	}
}

// A login code written by the previous release (no link id) is not completed on a link
// created after its callback.
func TestSsoCodeWithoutLinkIDIsNotCompletedOnALaterLink(t *testing.T) {
	for name, relink := range map[string]bool{"control": false, "relinked": true} {
		t.Run(name, func(t *testing.T) {
			e := newSsoEnv(t)
			ctx := context.Background()
			e.linkedPat(t)
			l, verifier, _, _ := e.signIn(t, "acme-idp", "sub-pat", linkedEmail)
			require.NotEmpty(t, l.Code)
			entry, err := e.m.ssoCodesKV.Get(l.Code)
			require.NoError(t, err)
			_, err = e.m.ssoCodesKV.Put(l.Code, stripLinkID(t, entry.Value()))
			require.NoError(t, err)
			if relink {
				ok, err := e.m.UnlinkIdentity(ctx, linkedEmail, "acme-idp")
				require.NoError(t, err)
				require.True(t, ok)
				require.NoError(t, e.m.LinkIdentity(ctx, linkedEmail, "acme-idp", "sub-new"))
			}
			_, err = e.m.CompleteSso(ctx, l.Code, verifier)
			if relink {
				require.ErrorIs(t, err, ErrSsoCodeInvalid, "an older build's code completed on a link made after its callback")
			} else {
				require.NoError(t, err)
			}
		})
	}
}

// An identity token whose single sign-on has ended (here: its link was removed) changes
// nothing: accepting an invitation with it is refused BEFORE the membership is enabled or
// the code consumed, and the code still works for a sign-in that stands.
func TestAnEndedSingleSignOnCannotAcceptAnInvitation(t *testing.T) {
	e := newSsoEnv(t)
	ctx := context.Background()
	require.NoError(t, e.db().WithContext(core.WithSystemContext(ctx)).AutoMigrate(&iam.Invitation{}))
	e.admin.SetViewerBaseline(ViewerAuthorities())
	require.NoError(t, e.store.CreateRole(ctx, &iam.Role{Scope: iam.ScopeTenant, Token: iam.TenantAdminRoleToken, Authorities: []string{"*"}}))
	_, err := e.admin.CreateIdentity(ctx, admin.CreateIdentityInput{Email: "boss@example.com", Password: "boss-pw", Enabled: true})
	require.NoError(t, err)
	_, err = e.admin.AddMembership(ctx, "boss@example.com", "acme", []string{iam.TenantAdminRoleToken})
	require.NoError(t, err)
	boss := auth.WithClaims(ctx, &auth.Claims{TokenType: auth.TokenTypeAccess, Tenant: "acme",
		Username: "boss@example.com", Authorities: []string{"*"}})

	e.ssoIdentity(t, linkedEmail, "acme-idp", "sub-pat")
	_, code, err := e.admin.InviteMember(boss, admin.InviteInput{Email: linkedEmail})
	require.NoError(t, err)
	got, _ := e.signInOK(t, "acme-idp", "sub-pat", linkedEmail)

	ok, err := e.m.UnlinkIdentity(ctx, linkedEmail, "acme-idp")
	require.NoError(t, err)
	require.True(t, ok)
	_, err = e.m.AcceptInvitation(ctx, code, nil, &got.IdentityToken)
	require.ErrorIs(t, err, ErrInvalidToken)
	id, err := e.store.IdentityByEmail(ctx, linkedEmail)
	require.NoError(t, err)
	mem := findMembership(id.Memberships, "acme")
	require.NotNil(t, mem)
	require.False(t, mem.Enabled, "an ended sign-in enabled the membership")

	// Control: linked again and signed in again, the same code is accepted -- it was not
	// consumed by the refused attempt.
	require.NoError(t, e.m.LinkIdentity(ctx, linkedEmail, "acme-idp", "sub-pat"))
	again, _ := e.signInOK(t, "acme-idp", "sub-pat", linkedEmail)
	_, err = e.m.AcceptInvitation(ctx, code, nil, &again.IdentityToken)
	require.NoError(t, err)
}

// The second-factor calls refuse an identity token whose single sign-on has ended, as every
// other exchange of one does.
func TestAnEndedSingleSignOnCannotReadItsSecondFactor(t *testing.T) {
	e := newSsoEnv(t)
	ctx := context.Background()
	e.linkedPat(t)
	got, _ := e.signInOK(t, "acme-idp", "sub-pat", linkedEmail)
	_, err := e.m.MfaStatusFor(ctx, got.IdentityToken)
	require.NoError(t, err, "control: a standing sign-in reads its status")

	ok, err := e.m.UnlinkIdentity(ctx, linkedEmail, "acme-idp")
	require.NoError(t, err)
	require.True(t, ok)
	_, err = e.m.MfaStatusFor(ctx, got.IdentityToken)
	require.ErrorIs(t, err, ErrInvalidToken)
}

// A link flow is finished only by the sign-in that began it: a password reset (which ends
// that sign-in by rotating the identity's epoch, leaving its record in place) before the
// provider returns refuses the link.
func TestLinkFlowEndsWithTheSessionThatBeganIt(t *testing.T) {
	for name, reset := range map[string]bool{"control": false, "password reset": true} {
		t.Run(name, func(t *testing.T) {
			e := newSsoEnv(t)
			ctx := context.Background()
			e.createMember(t, linkedEmail, "pw-1")
			ia, err := e.m.Login(ctx, linkedEmail, "pw-1")
			require.NoError(t, err)
			b, err := e.m.BeginSsoLink(ctx, ia.IdentityToken, ssoTestReturnTo, e.source())
			require.NoError(t, err)
			if reset {
				id, err := e.store.IdentityByEmail(ctx, linkedEmail)
				require.NoError(t, err)
				hash, err := bcrypt.GenerateFromPassword([]byte("pw-2"), bcrypt.MinCost)
				require.NoError(t, err)
				require.NoError(t, e.store.SetPasswordHash(ctx, id, string(hash)))
			}
			state, code := e.op.authorize(b.AuthorizationURL, "sub-pat", linkedEmail)
			l := e.callback(t, "acme-idp", url.Values{"state": {state}, "code": {code}})
			if reset {
				require.False(t, l.Linked, "a link begun by an ended sign-in was recorded")
				e.refused(t, l, "acme-idp", SsoOutcomeRefusedLinkSession)
			} else {
				require.True(t, l.Linked, "control: %+v", l)
			}
		})
	}
}
