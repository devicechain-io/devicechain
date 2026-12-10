// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"encoding/base32"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/credential"
	"github.com/devicechain-io/dc-microservice/credential/credentialtest"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/sourcelimit"
	"github.com/devicechain-io/dc-user-management/iam"
	nats "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

// A self-service link is completed only in the browser that began it, and an account whose
// password came from an invitation links only after signing in again.

// linkOf is the identity's link on acme-idp, or nil.
func (e *ssoEnv) linkOf(t *testing.T, email string) *iam.IdentityLink {
	t.Helper()
	ctx := context.Background()
	id, err := e.store.IdentityByEmail(ctx, email)
	require.NoError(t, err)
	links, err := e.store.LinksForIdentity(ctx, id.ID)
	require.NoError(t, err)
	for i := range links {
		return &links[i]
	}
	return nil
}

// passwordSignIn signs email in with password and returns the identity token.
func (e *ssoEnv) passwordSignIn(t *testing.T, email, password string) string {
	t.Helper()
	ia, err := e.m.Login(context.Background(), email, password)
	require.NoError(t, err)
	return ia.IdentityToken
}

// invitedMember creates email with a membership in acme whose password was set by redeeming
// an invitation, as AcceptInvitation sets it.
func (e *ssoEnv) invitedMember(t *testing.T, email, password string) {
	t.Helper()
	ctx := context.Background()
	e.createMember(t, email, "operator-set")
	id, err := e.store.IdentityByEmail(ctx, email)
	require.NoError(t, err)
	mem, err := e.store.MembershipByIdentityTenant(ctx, id.ID, "acme")
	require.NoError(t, err)
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	require.NoError(t, err)
	require.NoError(t, e.store.SetInvitedPasswordHash(ctx, id, mem, string(hash)))
}

// rewriteState rewrites the stored state record of a begun link through edit.
func (e *ssoEnv) rewriteState(t *testing.T, b *linkBegin, edit func(map[string]any)) {
	t.Helper()
	u, err := url.Parse(b.AuthorizationURL)
	require.NoError(t, err)
	key := u.Query().Get("state")
	entry, err := e.m.ssoStateKV.Get(key)
	require.NoError(t, err)
	var fields map[string]any
	require.NoError(t, json.Unmarshal(entry.Value(), &fields))
	edit(fields)
	raw, err := json.Marshal(fields)
	require.NoError(t, err)
	_, err = e.m.ssoStateKV.Put(key, raw)
	require.NoError(t, err)
}

// asPreviousRelease makes a begun link's state what the previous release writes: no browser
// binding and no step-up.
func asPreviousRelease(fields map[string]any) {
	fields["kind"] = ssoKindLink
	delete(fields, "code_challenge")
	delete(fields, "step_up")
}

// stateKeys lists the state bucket's keys; an empty bucket is the store's ErrNoKeysFound, and
// any other error fails the test rather than reading as "nothing written".
func stateKeys(t *testing.T, kv nats.KeyValue) []string {
	t.Helper()
	keys, err := kv.Keys()
	if errors.Is(err, nats.ErrNoKeysFound) {
		return nil
	}
	require.NoError(t, err)
	return keys
}

// previousReleaseCompletes is the previous release's callback dispatch (v1.14.0,
// identity/sso_flow.go, HandleSsoCallback's final switch): the state kinds it carries on to a
// finalizer. Any other kind it refuses as an invalid state.
func previousReleaseCompletes(kind string) bool {
	switch kind {
	case "login", "authorize", "link":
		return true
	}
	return false
}

// 🔴 Both directions of the rolling upgrade, on the previous release's state shapes. A link this
// release begins is of a kind the previous release refuses, so its return to an older pod fails
// closed instead of completing with neither the browser check nor the step-up (that release's
// finalizer has neither). A "link" state an older pod wrote completes here unbound (the shim),
// except for an invitation password (TestInvitationPasswordLinkWithoutAStepUpIsRefusedAtTheReturn).
func TestABoundLinkIsOfAKindThePreviousReleaseRefuses(t *testing.T) {
	e := newSsoEnv(t)
	ctx := context.Background()
	e.createMember(t, linkedEmail, "pw-1")
	token := e.passwordSignIn(t, linkedEmail, "pw-1")
	b, err := e.beginLink(ctx, token, SsoLinkReauth{})
	require.NoError(t, err)
	u, err := url.Parse(b.AuthorizationURL)
	require.NoError(t, err)
	entry, err := e.m.ssoStateKV.Get(u.Query().Get("state"))
	require.NoError(t, err)
	var stored struct{ Kind string }
	require.NoError(t, json.Unmarshal(entry.Value(), &stored))
	require.Equal(t, ssoKindBoundLink, stored.Kind)
	require.False(t, previousReleaseCompletes(stored.Kind), "a pod of the previous release would complete this link unbound")
	// Guards the stand-in itself: one that refused every kind would pass the line above.
	require.True(t, previousReleaseCompletes(ssoKindLink), "control: the previous release completes its own links")

	// A bound state is never taken for the previous release's: without its challenge it binds
	// nothing, and completes in no browser.
	e.rewriteState(t, b, func(f map[string]any) { delete(f, "code_challenge") })
	l := e.linkReturn(t, b, b.Cookie, "sub-pat", linkedEmail)
	e.refused(t, l, "acme-idp", SsoOutcomeRefusedLinkBrowser)
	require.Nil(t, e.linkOf(t, linkedEmail))
}

// A return in the wrong browser redeems nothing at the provider and leaves the link for the
// browser that began it: the address alone cannot void someone else's link.
func TestAWrongBrowserReturnLeavesTheLinkForTheRightOne(t *testing.T) {
	e := newSsoEnv(t)
	ctx := context.Background()
	e.createMember(t, linkedEmail, "pw-1")
	token := e.passwordSignIn(t, linkedEmail, "pw-1")
	b, err := e.beginLink(ctx, token, SsoLinkReauth{})
	require.NoError(t, err)
	l := e.linkReturn(t, b, nil, "sub-pat", linkedEmail)
	e.refused(t, l, "acme-idp", SsoOutcomeRefusedLinkBrowser)
	require.Zero(t, e.op.tokenHits.Load(), "a wrong-browser return redeemed the provider's code")
	l = e.linkReturn(t, b, b.Cookie, "sub-pat", linkedEmail)
	require.True(t, l.Linked, "the beginning browser still links after a stranger's attempt: %+v", l)
}

// A begin that cannot finish spends no recovery code: with no response to carry the cookie,
// or a state store that refuses the write, the code is still good afterwards.
func TestAFailedLinkBeginSpendsNoRecoveryCode(t *testing.T) {
	for name, breakIt := range map[string]func(e *ssoEnv) context.Context{
		"no response to bind": func(e *ssoEnv) context.Context { return context.Background() },
		"state write refused": func(e *ssoEnv) context.Context {
			e.m.ssoStateKV = refusingCreateKV{e.m.ssoStateKV}
			return dcgraphql.WithResponseCookies(context.Background(), http.Header{})
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newSsoEnv(t)
			e.withMfa(t)
			e.invitedMember(t, linkedEmail, "pw-inv")
			recovery, token := e.enrollTotp(t, linkedEmail, "pw-inv")
			state := e.m.ssoStateKV
			_, err := e.m.BeginSsoLink(breakIt(e), token, ssoTestReturnTo, SsoLinkReauth{Password: "pw-inv", MfaCode: recovery[0]}, e.source())
			require.ErrorIs(t, err, ErrSsoUnavailable)
			e.m.ssoStateKV = state
			b, err := e.beginLink(context.Background(), token, SsoLinkReauth{Password: "pw-inv", MfaCode: recovery[0]})
			require.NoError(t, err, "the failed begin spent the recovery code")
			l := e.linkReturn(t, b, b.Cookie, "sub-pat", linkedEmail)
			require.True(t, l.Linked, "%+v", l)
		})
	}
}

func TestLinkCompletesOnlyInTheBrowserThatBeganIt(t *testing.T) {
	e := newSsoEnv(t)
	ctx := context.Background()
	e.createMember(t, linkedEmail, "pw-1")
	token := e.passwordSignIn(t, linkedEmail, "pw-1")

	b, err := e.beginLink(ctx, token, SsoLinkReauth{})
	require.NoError(t, err)
	require.NotNil(t, b.Cookie, "the begin binds the browser")
	require.Equal(t, ssoLinkSecureCookie, b.Cookie.Name)
	require.True(t, b.Cookie.HttpOnly)
	require.True(t, b.Cookie.Secure)
	require.Equal(t, "/", b.Cookie.Path)

	// The address followed in a browser with no cookie: a person the begun address was sent to,
	// signed in at the provider as the account's owner.
	// Each refusal below is checked by its own class and by the count moving by one, so a later
	// one cannot pass on an earlier one's count or on an unrelated error.
	l := e.linkReturn(t, b, nil, "sub-pat", linkedEmail)
	e.refused(t, l, "acme-idp", SsoOutcomeRefusedLinkBrowser)
	require.Equal(t, "link_browser_mismatch", l.Error)
	require.Equal(t, 1, e.metrics.count("acme-idp", SsoOutcomeRefusedLinkBrowser))
	require.Nil(t, e.linkOf(t, linkedEmail), "a return in another browser recorded a link")

	// A browser holding the cookie of ANOTHER begin.
	b, err = e.beginLink(ctx, token, SsoLinkReauth{})
	require.NoError(t, err)
	b2, err := e.beginLink(ctx, token, SsoLinkReauth{})
	require.NoError(t, err)
	l = e.linkReturn(t, b, b2.Cookie, "sub-pat", linkedEmail)
	e.refused(t, l, "acme-idp", SsoOutcomeRefusedLinkBrowser)
	require.Equal(t, "link_browser_mismatch", l.Error)
	require.Equal(t, 2, e.metrics.count("acme-idp", SsoOutcomeRefusedLinkBrowser))
	require.Nil(t, e.linkOf(t, linkedEmail))

	// A cookie of the right name with a forged value.
	b, err = e.beginLink(ctx, token, SsoLinkReauth{})
	require.NoError(t, err)
	forged := &http.Cookie{Name: b.Cookie.Name, Value: strings.Repeat("A", 43)}
	l = e.linkReturn(t, b, forged, "sub-pat", linkedEmail)
	e.refused(t, l, "acme-idp", SsoOutcomeRefusedLinkBrowser)
	require.Equal(t, "link_browser_mismatch", l.Error)
	require.Equal(t, 3, e.metrics.count("acme-idp", SsoOutcomeRefusedLinkBrowser))

	// Control: the browser that began.
	l = e.linkReturn(t, b2, b2.Cookie, "sub-pat", linkedEmail)
	require.True(t, l.Linked, "the beginning browser links: %+v", l)
	require.NotNil(t, e.linkOf(t, linkedEmail))
}

// A begin with no response to set the cookie on (a caller outside the HTTP handler, a
// websocket) is refused rather than answered with a flow any browser could complete.
func TestLinkBeginWithNoResponseToBindIsRefused(t *testing.T) {
	e := newSsoEnv(t)
	ctx := context.Background()
	e.createMember(t, linkedEmail, "pw-1")
	token := e.passwordSignIn(t, linkedEmail, "pw-1")
	_, err := e.m.BeginSsoLink(ctx, token, ssoTestReturnTo, SsoLinkReauth{}, e.source())
	require.ErrorIs(t, err, ErrSsoUnavailable)
	require.Empty(t, stateKeys(t, e.m.ssoStateKV), "a refused begin wrote a state record")
}

// The cookie's flavour follows the issuer: a __Host- cookie needs Secure, which a browser
// keeps only from https.
func TestLinkCookieOverPlainHttpIsNotHostPrefixed(t *testing.T) {
	e := newSsoEnv(t)
	e.m.issuerUrl = "http://dc.example.com"
	require.Equal(t, ssoLinkCookie, e.m.SsoLinkCookieName())
	require.False(t, e.m.ssoLinkCookieSecure())
	e.m.issuerUrl = ssoTestIssuerURL
	require.Equal(t, ssoLinkSecureCookie, e.m.SsoLinkCookieName())
}

// 🔴 The rolling-upgrade window: a link begun on a pod of the previous release has no browser
// binding, and is completed as that release completes it. Remove with the shim in v1.16.
func TestLinkBegunByThePreviousReleaseStillCompletes(t *testing.T) {
	e := newSsoEnv(t)
	ctx := context.Background()
	e.createMember(t, linkedEmail, "pw-1")
	token := e.passwordSignIn(t, linkedEmail, "pw-1")
	b, err := e.beginLink(ctx, token, SsoLinkReauth{})
	require.NoError(t, err)
	e.rewriteState(t, b, asPreviousRelease)
	l := e.linkReturn(t, b, nil, "sub-pat", linkedEmail)
	require.True(t, l.Linked, "a previous release's begin completes during the upgrade: %+v", l)
}

// withMfa gives the environment what a second factor needs, as main builds it.
func (e *ssoEnv) withMfa(t *testing.T) {
	t.Helper()
	generous := credential.Policy{Free: 1000, Base: time.Second, Cap: time.Minute}
	checker, err := credential.NewChecker(credentialtest.NewStore(), map[credential.Kind]credential.Policy{
		credential.KindIdentity: generous, credential.KindOAuthClient: generous,
		credential.KindTotp: {Unthrottled: true},
	})
	require.NoError(t, err)
	e.m.credentials = checker
	e.m.SetMfaStore(jetStreamBucket(t, "mfa-challenges"))
	roomy := sourcelimit.Limits{Burst: 100000, Every: time.Microsecond, MaxKeys: 100}
	e.m.mfaLimiter = beginLimiter{perSource: sourcelimit.Must(roomy), global: sourcelimit.Must(roomy)}
}

// enrollTotp enrols a TOTP factor for email and returns its recovery codes and the identity
// token of the sign-in the confirmation hands back.
func (e *ssoEnv) enrollTotp(t *testing.T, email, password string) ([]string, string) {
	t.Helper()
	ctx := context.Background()
	token := e.passwordSignIn(t, email, password)
	enr, err := e.m.BeginTotpEnrollment(ctx, token, password)
	require.NoError(t, err)
	seed, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(enr.Secret)
	require.NoError(t, err)
	res, err := e.m.ConfirmTotpEnrollment(ctx, token, password, credential.GenerateTOTP(seed, time.Now()))
	require.NoError(t, err)
	return res.RecoveryCodes, res.Auth.IdentityToken
}

func TestInvitationPasswordLinksOnlyAfterSigningInAgain(t *testing.T) {
	e := newSsoEnv(t)
	ctx := context.Background()
	e.invitedMember(t, linkedEmail, "pw-inv")
	token := e.passwordSignIn(t, linkedEmail, "pw-inv")

	// The password session alone is not enough.
	_, err := e.beginLink(ctx, token, SsoLinkReauth{})
	require.ErrorIs(t, err, ErrSsoLinkStepUpRequired)
	// A wrong password is refused, without saying which secret was wrong.
	_, err = e.beginLink(ctx, token, SsoLinkReauth{Password: "nope"})
	require.ErrorIs(t, err, ErrSsoLinkStepUpFailed)
	require.Empty(t, stateKeys(t, e.m.ssoStateKV), "a refused step-up left a state record")

	// The password again: the link proceeds and completes.
	b, err := e.beginLink(ctx, token, SsoLinkReauth{Password: "pw-inv"})
	require.NoError(t, err)
	l := e.linkReturn(t, b, b.Cookie, "sub-pat", linkedEmail)
	require.True(t, l.Linked, "a stepped-up invitation account links: %+v", l)
}

// With a second factor enrolled the step-up needs a code as well. A TOTP code's attempt is a
// PostgreSQL statement (TestMfaPgLinkStepUpTakesATotpCode); here the code is a recovery code,
// which goes through the same re-check.
func TestInvitationPasswordWithASecondFactorNeedsTheCodeToo(t *testing.T) {
	e := newSsoEnv(t)
	e.withMfa(t)
	ctx := context.Background()
	e.invitedMember(t, linkedEmail, "pw-inv")
	recovery, token := e.enrollTotp(t, linkedEmail, "pw-inv")
	id, err := e.store.IdentityByEmail(ctx, linkedEmail)
	require.NoError(t, err)
	require.True(t, id.PasswordFromInvitation, "enrolling a factor keeps the invitation password's scope")

	_, err = e.beginLink(ctx, token, SsoLinkReauth{})
	require.ErrorIs(t, err, ErrSsoLinkStepUpRequired)
	_, err = e.beginLink(ctx, token, SsoLinkReauth{Password: "pw-inv"})
	require.ErrorIs(t, err, ErrSsoLinkMfaRequired)
	_, err = e.beginLink(ctx, token, SsoLinkReauth{Password: "pw-inv", MfaCode: "ABCD-EFGH-JKMN-PQRS"})
	require.ErrorIs(t, err, ErrSsoLinkStepUpFailed)
	_, err = e.beginLink(ctx, token, SsoLinkReauth{Password: "nope", MfaCode: recovery[0]})
	require.ErrorIs(t, err, ErrSsoLinkStepUpFailed)
	require.Empty(t, stateKeys(t, e.m.ssoStateKV), "a refused step-up left a state record")

	// Control: the password and a code -- the same code the wrong password came with, which
	// that refusal did not spend.
	b, err := e.beginLink(ctx, token, SsoLinkReauth{Password: "pw-inv", MfaCode: recovery[0]})
	require.NoError(t, err)
	l := e.linkReturn(t, b, b.Cookie, "sub-pat", linkedEmail)
	require.True(t, l.Linked, "%+v", l)
}

// An account whose password an operator set needs no step-up; one that gives a password
// anyway has it checked.
func TestOperatorPasswordLinksWithoutAStepUp(t *testing.T) {
	e := newSsoEnv(t)
	ctx := context.Background()
	e.createMember(t, linkedEmail, "pw-1")
	token := e.passwordSignIn(t, linkedEmail, "pw-1")
	_, err := e.beginLink(ctx, token, SsoLinkReauth{Password: "wrong"})
	require.ErrorIs(t, err, ErrSsoLinkStepUpFailed)
	b, err := e.beginLink(ctx, token, SsoLinkReauth{})
	require.NoError(t, err)
	l := e.linkReturn(t, b, b.Cookie, "sub-pat", linkedEmail)
	require.True(t, l.Linked, "%+v", l)
}

// The step-up is judged again at the provider's return, on the identity as it is then: a begin
// that did not step up (the previous release's, or one made before the password came from an
// invitation) links nothing for an invitation password.
func TestInvitationPasswordLinkWithoutAStepUpIsRefusedAtTheReturn(t *testing.T) {
	t.Run("previous release's begin", func(t *testing.T) {
		e := newSsoEnv(t)
		ctx := context.Background()
		e.invitedMember(t, linkedEmail, "pw-inv")
		token := e.passwordSignIn(t, linkedEmail, "pw-inv")
		b, err := e.beginLink(ctx, token, SsoLinkReauth{Password: "pw-inv"})
		require.NoError(t, err)
		e.rewriteState(t, b, asPreviousRelease)
		l := e.linkReturn(t, b, nil, "sub-pat", linkedEmail)
		e.refused(t, l, "acme-idp", SsoOutcomeRefusedLinkStepUp)
		require.Equal(t, "link_step_up_required", l.Error)
		require.Nil(t, e.linkOf(t, linkedEmail))
	})
	t.Run("password came from an invitation meanwhile", func(t *testing.T) {
		e := newSsoEnv(t)
		ctx := context.Background()
		e.createMember(t, linkedEmail, "pw-1")
		token := e.passwordSignIn(t, linkedEmail, "pw-1")
		b, err := e.beginLink(ctx, token, SsoLinkReauth{})
		require.NoError(t, err)
		// Flip the column alone, as a concurrent redemption would, without rotating the epoch
		// (the rotation would end the session and refuse the link for another reason).
		require.NoError(t, e.db().Model(&iam.Identity{}).Where("email = ?", linkedEmail).
			Update("password_from_invitation", true).Error)
		l := e.linkReturn(t, b, b.Cookie, "sub-pat", linkedEmail)
		e.refused(t, l, "acme-idp", SsoOutcomeRefusedLinkStepUp)
		require.Nil(t, e.linkOf(t, linkedEmail))
	})
}

// refusingCreateKV fails every state write, as a full or unreachable bucket would.
type refusingCreateKV struct{ nats.KeyValue }

func (refusingCreateKV) Create(string, []byte) (uint64, error) {
	return 0, nats.ErrKeyValueConfigRequired
}

// A begin that wrote no state sets no cookie: it would replace the binding of a link this
// browser already has under way, which then could not complete.
func TestAFailedLinkBeginLeavesTheBrowsersBindingAlone(t *testing.T) {
	for name, fail := range map[string]bool{"control": false, "state write fails": true} {
		t.Run(name, func(t *testing.T) {
			e := newSsoEnv(t)
			ctx := context.Background()
			e.createMember(t, linkedEmail, "pw-1")
			token := e.passwordSignIn(t, linkedEmail, "pw-1")
			if fail {
				e.m.ssoStateKV = refusingCreateKV{e.m.ssoStateKV}
			}
			h := http.Header{}
			_, err := e.m.BeginSsoLink(dcgraphql.WithResponseCookies(ctx, h), token, ssoTestReturnTo, SsoLinkReauth{}, e.source())
			if !fail {
				require.NoError(t, err)
				require.Len(t, h.Values("Set-Cookie"), 1, "control: a begin sets its cookie")
				return
			}
			require.Error(t, err)
			require.Empty(t, h.Values("Set-Cookie"), "a begin that wrote no state replaced the browser's cookie")
		})
	}
}

// A password given is checked, even an empty one: it is not taken for one left out.
func TestAnEmptyPasswordGivenIsChecked(t *testing.T) {
	e := newSsoEnv(t)
	ctx := context.Background()
	e.createMember(t, linkedEmail, "pw-1")
	token := e.passwordSignIn(t, linkedEmail, "pw-1")
	_, err := e.beginLink(ctx, token, SsoLinkReauth{PasswordGiven: true})
	require.ErrorIs(t, err, ErrSsoLinkStepUpFailed)
}

// A password reset (or a revoke) that lands after the return's checks and before the link is
// written ends the sign-in that began it: the link is written under that sign-in's epoch, in a
// transaction that holds the identity row, so it is refused rather than outliving the reset.
func TestALinkIsNotWrittenAfterItsSignInEnded(t *testing.T) {
	for name, rotate := range map[string]bool{"control": false, "reset meanwhile": true} {
		t.Run(name, func(t *testing.T) {
			e := newSsoEnv(t)
			ctx := context.Background()
			e.createMember(t, linkedEmail, "pw-1")
			token := e.passwordSignIn(t, linkedEmail, "pw-1")
			b, err := e.beginLink(ctx, token, SsoLinkReauth{})
			require.NoError(t, err)
			id, err := e.store.IdentityByEmail(ctx, linkedEmail)
			require.NoError(t, err)
			var fired *atomic.Bool
			if rotate {
				fired = inTxOnLockedRead(t, e.db(), "test:reset-before-link", "iam_identities", func(tx *gorm.DB) {
					require.NoError(t, tx.Exec("UPDATE iam_identities SET session_epoch = ? WHERE id = ?", "reset-meanwhile", id.ID).Error)
				})
			}
			l := e.linkReturn(t, b, b.Cookie, "sub-pat", linkedEmail)
			if !rotate {
				require.True(t, l.Linked, "control: %+v", l)
				return
			}
			require.True(t, fired.Load(), "the reset was never staged")
			e.refused(t, l, "acme-idp", SsoOutcomeRefusedLinkSession)
			require.Nil(t, e.linkOf(t, linkedEmail), "a link was written after its sign-in ended")
		})
	}
}

// A wrong-browser return leaves the state, so its address can be replayed until the state
// expires: every refusal is counted, but only the first is journalled.
func TestAReplayedWrongBrowserReturnIsJournalledOnce(t *testing.T) {
	e := newSsoEnv(t)
	ctx := context.Background()
	e.createMember(t, linkedEmail, "pw-1")
	token := e.passwordSignIn(t, linkedEmail, "pw-1")
	b, err := e.beginLink(ctx, token, SsoLinkReauth{})
	require.NoError(t, err)
	before := e.auditCount(t, rdb.AuditOpSsoRefused)
	for i := 0; i < 3; i++ {
		l := e.linkReturn(t, b, nil, "sub-pat", linkedEmail)
		require.Equal(t, "link_browser_mismatch", l.Error)
	}
	require.Equal(t, 3, e.metrics.count("acme-idp", SsoOutcomeRefusedLinkBrowser), "every refusal is counted")
	require.Equal(t, before+1, e.auditCount(t, rdb.AuditOpSsoRefused), "a replayed refusal was journalled again")
	// The row names the identity the link was begun for: no provider asserted anything, and
	// who followed the address is not known.
	var row rdb.AuditEvent
	require.NoError(t, e.db().WithContext(core.WithSystemContext(ctx)).
		Where("operation = ?", rdb.AuditOpSsoRefused).Order("id DESC").First(&row).Error)
	require.Equal(t, linkedEmail, row.Actor, "the refusal was journalled with no actor")
	l := e.linkReturn(t, b, b.Cookie, "sub-pat", linkedEmail)
	require.True(t, l.Linked, "the beginning browser still links: %+v", l)
}

// Signing out of the one session that began a link ends it without rotating the epoch; a link
// written as that happens is taken back rather than outliving the sign-in.
func TestALinkWhoseSessionEndedAsItWasWrittenIsTakenBack(t *testing.T) {
	for name, signOut := range map[string]bool{"control": false, "signed out meanwhile": true} {
		t.Run(name, func(t *testing.T) {
			e := newSsoEnv(t)
			ctx := context.Background()
			e.createMember(t, linkedEmail, "pw-1")
			token := e.passwordSignIn(t, linkedEmail, "pw-1")
			b, err := e.beginLink(ctx, token, SsoLinkReauth{})
			require.NoError(t, err)
			var fired *atomic.Bool
			if signOut {
				fired = inTxOnLockedRead(t, e.db(), "test:sign-out-during-link", "iam_identities", func(*gorm.DB) {
					for _, k := range sessionKeysFor(t, e.m.refreshKV, linkedEmail) {
						require.NoError(t, e.m.refreshKV.Delete(k))
					}
				})
			}
			l := e.linkReturn(t, b, b.Cookie, "sub-pat", linkedEmail)
			if !signOut {
				require.True(t, l.Linked, "control: %+v", l)
				return
			}
			require.True(t, fired.Load(), "the sign-out was never staged")
			e.refused(t, l, "acme-idp", SsoOutcomeRefusedLinkSession)
			require.Nil(t, e.linkOf(t, linkedEmail), "a link outlived the sign-in that began it")
		})
	}
}
