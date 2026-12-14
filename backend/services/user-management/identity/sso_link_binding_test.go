// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"database/sql"
	"encoding/json"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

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
		// Questions asked inside a transaction (the group sync's own link check) are not
		// counted: the relink is staged between the callback's own steps.
		if _, inTx := db.Statement.ConnPool.(*sql.Tx); inTx {
			return
		}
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
	// The first link question is the callback resolving sub-pat; the relink lands right
	// before the second (before the provider's groups are applied) or the third (before the
	// code is written). A relink to the SAME account is a new link too.
	for _, tc := range []struct {
		name   string
		nth    int32
		newSub string
	}{
		{"relinked to another account before the groups", 2, "sub-new"},
		{"relinked to the same account before the groups", 2, "sub-pat"},
		{"relinked to another account before the code", 3, "sub-new"},
		{"relinked to the same account before the code", 3, "sub-pat"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newSsoEnv(t)
			e.linkedPat(t)
			fired := e.relinkDuringCallback(t, tc.nth, tc.newSub)
			l, verifier, _, _ := e.signIn(t, "acme-idp", "sub-pat", linkedEmail)
			require.True(t, fired.Load(), "the relink never ran inside the callback")
			if l.Code != "" {
				_, err := e.m.CompleteSso(context.Background(), l.Code, verifier)
				require.ErrorIs(t, err, ErrSsoCodeInvalid, "a sign-in resolved through the removed link started on its replacement")
			}
			e.refused(t, l, "acme-idp", SsoOutcomeRefusedLinkRequired)
		})
	}
}

// Two first sign-ins of one person race to provision it. The loser reaches the winner's
// identity through its link and is held to the same rules as any linked sign-in: here the
// winner's identity was disabled before the loser read it.
func TestJitRaceLoserIsHeldToTheLinkedRules(t *testing.T) {
	for name, disable := range map[string]bool{"control": false, "winner disabled": true} {
		t.Run(name, func(t *testing.T) {
			e := newSsoEnv(t)
			e.jit(t, "acme-idp", true)
			const nia = "nia@" + ssoTestDomain
			var fired atomic.Bool
			// Staged right after the loser finds no identity with the address, so its own
			// provisioning then collides with the winner's.
			require.NoError(t, e.db().Callback().Query().After("gorm:query").Register("test:jit-race", func(db *gorm.DB) {
				if db.Statement.Table != "iam_identities" || db.RowsAffected != 0 || !fired.CompareAndSwap(false, true) {
					return
				}
				// The winner provisions first, and is then disabled.
				id := e.ssoIdentity(t, nia, "acme-idp", "sub-nia")
				if disable {
					require.NoError(t, e.store.SetIdentityEnabled(context.Background(), id, false))
				}
			}))
			l, verifier, _, _ := e.signIn(t, "acme-idp", "sub-nia", nia)
			require.True(t, fired.Load(), "the race was never staged")
			if !disable {
				require.NotEmpty(t, l.Code, "control: the loser signs in as the winner: %+v", l)
				_, err := e.m.CompleteSso(context.Background(), l.Code, verifier)
				require.NoError(t, err)
				return
			}
			e.refused(t, l, "acme-idp", SsoOutcomeRefusedIdentityDisabled)
		})
	}
}

// A login code is ended by a rotation of the identity's session epoch in the minute before it
// is redeemed, as every sign-in of the identity is. A code from v1.14 (neither
// epoch nor link id) is not checked: that is the rolling-upgrade window ssoCode documents, which
// closes one code lifetime after the last older pod stops.
func TestSsoCodeIsEndedByASessionRevoke(t *testing.T) {
	for _, tc := range []struct {
		name          string
		revoke, strip bool
		wantErr       bool
	}{
		{"control", false, false, false},
		{"revoked", true, false, true},
		{"v1.14 code", true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newSsoEnv(t)
			ctx := context.Background()
			e.linkedPat(t)
			l, verifier, _, _ := e.signIn(t, "acme-idp", "sub-pat", linkedEmail)
			require.NotEmpty(t, l.Code)
			if tc.strip {
				entry, err := e.m.ssoCodesKV.Get(l.Code)
				require.NoError(t, err)
				var fields map[string]any
				require.NoError(t, json.Unmarshal(entry.Value(), &fields))
				// v1.14 writes neither field.
				require.NotEmpty(t, fields["epoch"], "a new code carries the epoch")
				require.NotZero(t, fields["link_id"], "a new code carries the link")
				delete(fields, "epoch")
				delete(fields, "link_id")
				raw, err := json.Marshal(fields)
				require.NoError(t, err)
				_, err = e.m.ssoCodesKV.Put(l.Code, raw)
				require.NoError(t, err)
			}
			if tc.revoke {
				_, err := e.m.RevokeSessions(ctx, linkedEmail)
				require.NoError(t, err)
			}
			_, err := e.m.CompleteSso(ctx, l.Code, verifier)
			if tc.wantErr {
				require.ErrorIs(t, err, ErrSsoCodeInvalid)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestLegacySsoCodeExpiresByAnchorEvenWhileItIsStored(t *testing.T) {
	for _, tc := range []struct {
		name string
		age  time.Duration
	}{
		{"inside", 70*time.Second - time.Nanosecond},
		{"outside", 70*time.Second + time.Nanosecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newSsoEnv(t)
			e.linkedPat(t)
			link := e.linkOf(t, linkedEmail)
			require.NotNil(t, link)
			// Both anchors follow the creation of the link on synctest's clock.
			require.NoError(t, e.db().Model(link).UpdateColumn("created_at", time.Unix(1, 0)).Error)
			conn := e.reloadConn(t, "acme-idp")
			verifier, challenge := verifierPair()
			code, err := randomKey()
			require.NoError(t, err)

			// Keep the code present independently of its age on the redemption clock.
			codes, sessions := &codesKVStub{}, &refreshKVStub{}
			e.m.SetSsoStores(e.m.ssoStateKV, codes)
			e.m.SetSessionStore(sessions)
			synctest.Test(t, func(t *testing.T) {
				raw, err := json.Marshal(ssoCode{
					Kind: ssoKindLogin, ConnectionID: conn.ID, Email: linkedEmail,
					CodeChallenge: challenge, Anchor: time.Now().Add(-tc.age).UTC(),
				})
				require.NoError(t, err)
				_, err = codes.Create(code, raw)
				require.NoError(t, err)
				result, err := e.m.CompleteSso(t.Context(), code, verifier)
				if tc.name == "inside" {
					require.NoError(t, err)
					require.NotEmpty(t, result.IdentityToken)
					require.Len(t, sessions.entries, 2, "the session and its index were stored")
				} else {
					require.ErrorIs(t, err, ErrSsoCodeInvalid)
					require.Nil(t, result)
					require.Empty(t, sessions.entries, "expired code wrote a session")
				}
			})
		})
	}
}

// stripLinkID rewrites a stored session without its link_id, as v1.14 wrote it.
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

// A single sign-on recorded by v1.14 (no link id) is held to the connection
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

// A login code with exactly one of link_id and epoch is a shape no released callback wrote
// (v1.14 wrote neither, v1.15 writes both) and is refused. A v1.14 code, with neither, is still
// completed on the link that existed at its callback and refused on a link made after it.
func TestSsoCodeWithMissingBindings(t *testing.T) {
	for _, tc := range []struct {
		name    string
		missing []string
		relink  bool
		ok      bool
	}{
		{"link_id only missing", []string{"link_id"}, false, false},
		{"epoch only missing", []string{"epoch"}, false, false},
		{"v1.14 code", []string{"link_id", "epoch"}, false, true},
		{"v1.14 code on a replacement link", []string{"link_id", "epoch"}, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newSsoEnv(t)
			ctx := context.Background()
			e.linkedPat(t)
			l, verifier, _, _ := e.signIn(t, "acme-idp", "sub-pat", linkedEmail)
			require.NotEmpty(t, l.Code)
			entry, err := e.m.ssoCodesKV.Get(l.Code)
			require.NoError(t, err)
			var fields map[string]any
			require.NoError(t, json.Unmarshal(entry.Value(), &fields))
			require.NotEmpty(t, fields["epoch"])
			require.NotZero(t, fields["link_id"])
			for _, missing := range tc.missing {
				delete(fields, missing)
			}
			raw, err := json.Marshal(fields)
			require.NoError(t, err)
			_, err = e.m.ssoCodesKV.Put(l.Code, raw)
			require.NoError(t, err)
			if tc.relink {
				unlinked, err := e.m.UnlinkIdentity(ctx, linkedEmail, "acme-idp")
				require.NoError(t, err)
				require.True(t, unlinked)
				require.NoError(t, e.m.LinkIdentity(ctx, linkedEmail, "acme-idp", "sub-new"))
			}
			sessions := &refreshKVStub{}
			e.m.SetSessionStore(sessions)
			got, err := e.m.CompleteSso(ctx, l.Code, verifier)
			if tc.ok {
				require.NoError(t, err)
				require.NotEmpty(t, got.IdentityToken)
				return
			}
			require.ErrorIs(t, err, ErrSsoCodeInvalid)
			require.Nil(t, got)
			require.Empty(t, sessions.entries, "a refused code wrote a session")
		})
	}
}

// v115LoginCode freezes the login fields written by v1.15.0's callback.
type v115LoginCode struct {
	Kind          string    `json:"kind"`
	ConnectionID  uint      `json:"connection_id"`
	Email         string    `json:"email"`
	CodeChallenge string    `json:"code_challenge"`
	Anchor        time.Time `json:"anchor"`
	LinkID        uint      `json:"link_id,omitempty"`
	Epoch         string    `json:"epoch,omitempty"`
}

func TestV115LoginCodeRollingCompatibility(t *testing.T) {
	e := newSsoEnv(t)
	ctx := context.Background()
	e.linkedPat(t)
	conn := e.reloadConn(t, "acme-idp")
	link := e.linkOf(t, linkedEmail)
	id, err := e.store.IdentityByEmail(ctx, linkedEmail)
	require.NoError(t, err)

	t.Run("v1.15 to v1.16", func(t *testing.T) {
		verifier, challenge := verifierPair()
		raw, err := json.Marshal(v115LoginCode{
			Kind: "login", ConnectionID: conn.ID, Email: linkedEmail, CodeChallenge: challenge,
			Anchor: time.Now().UTC(), LinkID: link.ID, Epoch: id.SessionEpoch,
		})
		require.NoError(t, err)
		code, err := randomKey()
		require.NoError(t, err)
		_, err = e.m.ssoCodesKV.Create(code, raw)
		require.NoError(t, err)
		got, err := e.m.CompleteSso(ctx, code, verifier)
		require.NoError(t, err)
		require.NotEmpty(t, got.IdentityToken)
	})
	t.Run("v1.16 to v1.15", func(t *testing.T) {
		got, verifier, _, _ := e.signIn(t, "acme-idp", "sub-pat", linkedEmail)
		entry, err := e.m.ssoCodesKV.Get(got.Code)
		require.NoError(t, err)
		var rec v115LoginCode
		require.NoError(t, json.Unmarshal(entry.Value(), &rec))
		require.Equal(t, "login", rec.Kind)
		require.Equal(t, conn.ID, rec.ConnectionID)
		require.Equal(t, linkedEmail, rec.Email)
		require.True(t, verifyPKCE(verifier, rec.CodeChallenge))
		require.WithinDuration(t, time.Now(), rec.Anchor, 70*time.Second)
		require.Equal(t, link.ID, rec.LinkID)
		require.Equal(t, id.SessionEpoch, rec.Epoch)
	})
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
			b, err := e.beginLink(ctx, ia.IdentityToken, SsoLinkReauth{})
			require.NoError(t, err)
			if reset {
				id, err := e.store.IdentityByEmail(ctx, linkedEmail)
				require.NoError(t, err)
				hash, err := bcrypt.GenerateFromPassword([]byte("pw-2"), bcrypt.MinCost)
				require.NoError(t, err)
				require.NoError(t, e.store.SetPasswordHash(ctx, id, string(hash)))
			}
			l := e.linkReturn(t, b, b.Cookie, "sub-pat", linkedEmail)
			if reset {
				require.False(t, l.Linked, "a link begun by an ended sign-in was recorded")
				e.refused(t, l, "acme-idp", SsoOutcomeRefusedLinkSession)
			} else {
				require.True(t, l.Linked, "control: %+v", l)
			}
		})
	}
}

// mappedPat links pat (no membership yet) on acme-idp and maps the provider group "ops" to a
// role in acme, so a sign-in that reaches the group sync creates a managed membership.
func (e *ssoEnv) mappedPat(t *testing.T) {
	t.Helper()
	e.tenantRole(t, "viewer", "device:read")
	e.mapping(t, "acme-idp", "acme", "ops", "viewer")
	e.idpGroups("ops")
	e.ssoIdentity(t, linkedEmail, "acme-idp", "sub-pat")
}

// A refused callback changes no membership: a relink before the groups are applied leaves
// pat with no managed membership, where the unchanged sign-in creates one.
func TestRefusedCallbackChangesNoMembership(t *testing.T) {
	t.Run("control", func(t *testing.T) {
		e := newSsoEnv(t)
		e.mappedPat(t)
		e.signInOK(t, "acme-idp", "sub-pat", linkedEmail)
		require.NotNil(t, e.membership(t, linkedEmail, "acme"), "control: the group sync created the membership")
	})
	t.Run("relinked before the groups", func(t *testing.T) {
		e := newSsoEnv(t)
		e.mappedPat(t)
		fired := e.relinkDuringCallback(t, 2, "sub-new")
		l, _, _, _ := e.signIn(t, "acme-idp", "sub-pat", linkedEmail)
		require.True(t, fired.Load())
		e.refused(t, l, "acme-idp", SsoOutcomeRefusedLinkRequired)
		require.Nil(t, e.membership(t, linkedEmail, "acme"), "a refused sign-in's groups were applied")
	})
}

// The group sync commits a tenant's change only while the link the sign-in was resolved
// through stands: checked inside the membership transaction, so an unlink that wins the race
// rolls the change back rather than following it.
func TestGroupSyncCommitsOnlyOnAStandingLink(t *testing.T) {
	for name, unlink := range map[string]bool{"control": false, "unlinked": true} {
		t.Run(name, func(t *testing.T) {
			e := newSsoEnv(t)
			ctx := context.Background()
			e.mappedPat(t)
			conn := e.reloadConn(t, "acme-idp")
			id, err := e.store.IdentityByEmail(ctx, linkedEmail)
			require.NoError(t, err)
			link, err := e.store.LinkBySubject(ctx, conn.ID, "sub-pat")
			require.NoError(t, err)
			mappings, err := e.store.ListIdpRoleMappings(ctx, conn.ID)
			require.NoError(t, err)
			if unlink {
				ok, err := e.m.UnlinkIdentity(ctx, linkedEmail, "acme-idp")
				require.NoError(t, err)
				require.True(t, ok)
			}
			err = e.m.syncSsoMemberships(ctx, conn, id, link, map[string]struct{}{"ops": {}}, mappings)
			if unlink {
				require.ErrorIs(t, err, iam.ErrIdentityLinkGone)
				require.Nil(t, e.membership(t, linkedEmail, "acme"), "a sync through a removed link committed")
			} else {
				require.NoError(t, err)
				require.NotNil(t, e.membership(t, linkedEmail, "acme"))
			}
		})
	}
}

// A provisioned sign-in rests on the link it INSERTED. Here, right after provisioning, the
// new link is removed and the same external subject is linked to another identity: the
// sign-in must not come out as that other identity.
func TestJitSignInRestsOnTheInsertedLink(t *testing.T) {
	e := newSsoEnv(t)
	e.tenantRole(t, "viewer", "device:read")
	e.jit(t, "acme-idp", true, "viewer")
	const nia = "nia@" + ssoTestDomain
	const other = "other@" + ssoTestDomain
	e.ssoIdentity(t, other, "", "", "acme")
	var seen atomic.Int32
	var fired atomic.Bool
	require.NoError(t, e.db().Callback().Query().Before("gorm:query").Register("test:jit-relink", func(db *gorm.DB) {
		// The first link question is the miss that leads to provisioning; the next one comes
		// after the provisioning transaction has committed.
		if db.Statement.Table != "iam_identity_links" || fired.Load() || seen.Add(1) != 2 {
			return
		}
		fired.Store(true)
		ctx := context.Background()
		ok, err := e.m.UnlinkIdentity(ctx, nia, "acme-idp")
		require.NoError(t, err)
		require.True(t, ok)
		require.NoError(t, e.m.LinkIdentity(ctx, other, "acme-idp", "sub-nia"))
	}))
	l, verifier, _, _ := e.signIn(t, "acme-idp", "sub-nia", nia)
	require.True(t, fired.Load(), "the relink was never staged")
	if l.Code != "" {
		got, err := e.m.CompleteSso(context.Background(), l.Code, verifier)
		if err == nil {
			claims, verr := e.validator.ValidateIdentity(got.IdentityToken)
			require.NoError(t, verr)
			require.NotEqual(t, other, claims.Email, "the provisioned sign-in came out as the identity the subject was relinked to")
		}
	}
	e.refused(t, l, "acme-idp", SsoOutcomeRefusedLinkRequired)
}

// A redemption re-reads the identity's epoch after recording the session: a rotation in that
// gap refuses the code instead of minting a token from the epoch it ended.
func TestSsoRedemptionRefusesAnEpochRotatedWhileRecording(t *testing.T) {
	e := newSsoEnv(t)
	ctx := context.Background()
	e.linkedPat(t)
	l, verifier, _, _ := e.signIn(t, "acme-idp", "sub-pat", linkedEmail)
	require.NotEmpty(t, l.Code)
	var seen atomic.Int32
	var fired atomic.Bool
	require.NoError(t, e.db().Callback().Query().Before("gorm:query").Register("test:rotate-while-recording", func(db *gorm.DB) {
		// The redemption's first identity read is the one its checks use; the rotation lands
		// before the next.
		if db.Statement.Table != "iam_identities" || fired.Load() || seen.Add(1) != 2 {
			return
		}
		fired.Store(true)
		id, err := e.store.IdentityByEmail(ctx, linkedEmail)
		require.NoError(t, err)
		require.NoError(t, e.store.RotateSessionEpoch(ctx, id))
	}))
	before := sessionKeysFor(t, e.m.refreshKV, linkedEmail)
	_, err := e.m.CompleteSso(ctx, l.Code, verifier)
	require.True(t, fired.Load(), "the rotation was never staged")
	require.ErrorIs(t, err, ErrSsoCodeInvalid)
	// The refused redemption leaves no session record for "sign out everywhere" to count.
	require.ElementsMatch(t, before, sessionKeysFor(t, e.m.refreshKV, linkedEmail))
}
