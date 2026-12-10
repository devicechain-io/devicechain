// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"context"
	"encoding/base32"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/credential"
	"github.com/devicechain-io/dc-microservice/credential/credentialtest"
	dcgraphql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/sourcelimit"
	"github.com/devicechain-io/dc-user-management/iam"
	nats "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/bcrypt"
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
	delete(fields, "code_challenge")
	delete(fields, "step_up")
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
	l := e.linkReturn(t, b, nil, "sub-pat", linkedEmail)
	e.refused(t, l, "acme-idp", SsoOutcomeRefusedLinkBrowser)
	require.Equal(t, "link_browser_mismatch", l.Error)
	require.Nil(t, e.linkOf(t, linkedEmail), "a return in another browser recorded a link")

	// A browser holding the cookie of ANOTHER begin.
	b, err = e.beginLink(ctx, token, SsoLinkReauth{})
	require.NoError(t, err)
	b2, err := e.beginLink(ctx, token, SsoLinkReauth{})
	require.NoError(t, err)
	l = e.linkReturn(t, b, b2.Cookie, "sub-pat", linkedEmail)
	e.refused(t, l, "acme-idp", SsoOutcomeRefusedLinkBrowser)
	require.Nil(t, e.linkOf(t, linkedEmail))

	// A cookie of the right name with a forged value.
	b, err = e.beginLink(ctx, token, SsoLinkReauth{})
	require.NoError(t, err)
	forged := &http.Cookie{Name: b.Cookie.Name, Value: strings.Repeat("A", 43)}
	l = e.linkReturn(t, b, forged, "sub-pat", linkedEmail)
	e.refused(t, l, "acme-idp", SsoOutcomeRefusedLinkBrowser)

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
	keys, _ := e.m.ssoStateKV.Keys()
	require.Empty(t, keys, "a refused begin wrote a state record")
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
	keys, _ := e.m.ssoStateKV.Keys()
	require.Empty(t, keys, "a refused step-up wrote a state record")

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
	keys, _ := e.m.ssoStateKV.Keys()
	require.Empty(t, keys, "a refused step-up wrote a state record")

	// Control: the password and a code.
	b, err := e.beginLink(ctx, token, SsoLinkReauth{Password: "pw-inv", MfaCode: recovery[1]})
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
