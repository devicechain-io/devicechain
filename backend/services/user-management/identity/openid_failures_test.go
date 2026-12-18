// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-user-management/admin"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/stretchr/testify/require"
)

// providerSignIn is an enrolled account with a live two-factor session at the provider.
type providerSignIn struct {
	*mfaEnv
	op      *providerIssuer
	client  *iam.OAuthClient
	subject IdentitySubject
}

func newProviderSignIn(t *testing.T) *providerSignIn {
	t.Helper()
	e := newMfaEnv(t)
	op, client := configureOpenID(t, e.sessionEnv)
	_, err := e.admin.CreateIdentity(t.Context(), admin.CreateIdentityInput{Email: pwMember, Password: "pw-1", Enabled: true})
	require.NoError(t, err)
	confirmed, _ := enrollForMfaSessionRace(t, e.m, pwMember, "pw-1")
	subject, err := e.m.IdentitySubject(confirmed.Auth.IdentityToken)
	require.NoError(t, err)
	return &providerSignIn{mfaEnv: e, op: op, client: client, subject: subject}
}

func (s *providerSignIn) issue(t *testing.T, nonce string) (string, error) {
	t.Helper()
	p := ParseAuthorizeParams(openIDRequest())
	p.Nonce = nonce
	return s.op.IssueAuthorizationCode(t.Context(), s.client, p, s.subject, "")
}

func (s *providerSignIn) redeemCode(t *testing.T, code string) (*OAuthTokens, error) {
	t.Helper()
	return s.op.RedeemAuthorizationCode(t.Context(), code, sessClient, sessRedirect, sessVerifier, nil)
}

// approve posts a consent whose record and cookie are genuine.
func (s *providerSignIn) approve(t *testing.T, handle string, change func(url.Values)) *httptest.ResponseRecorder {
	t.Helper()
	v := openIDRequest()
	v.Set("nonce", handle)
	data, err := json.Marshal(providerConsent{Params: ParseAuthorizeParams(v), Subject: s.subject})
	require.NoError(t, err)
	_, err = s.m.codesKV.Create(consentKey("browser", handle), data)
	require.NoError(t, err)
	v.Set("step", "consent")
	v.Set("action", "allow")
	v.Set("continuation", handle)
	if change != nil {
		change(v)
	}
	return postProvider(AuthorizeHandler(s.op), v, &http.Cookie{Name: consentCookie, Value: "browser"})
}

// The documented zero lifetime means the default one, and a session in its last moment
// ends the sign-in rather than reporting a server fault.
func TestOpenIDTokenLifetime(t *testing.T) {
	s := newProviderSignIn(t)
	built := NewProviderManager(nil, s.m.db, nil, s.m.secrets, 0, 0, consoleIssuer, s.m.credentials)
	built.issuerName, built.refreshKV, built.codesKV = consoleIssuer, s.m.refreshKV, s.m.codesKV
	built.activeKey, built.activeKid = s.m.activeKey, s.m.activeKid
	code, err := s.issue(t, "default")
	require.NoError(t, err)
	tokens, err := (&providerIssuer{Manager: built, clientID: sessClient, callback: sessRedirect}).
		RedeemAuthorizationCode(t.Context(), code, sessClient, sessRedirect, sessVerifier, nil)
	require.NoError(t, err)
	require.Equal(t, 300, tokens.ExpiresIn)

	code, err = s.issue(t, "ending")
	require.NoError(t, err)
	session, err := s.m.loadSession(s.subject.SessionID, pwMember)
	require.NoError(t, err)
	s.m.now = func() time.Time { return session.Anchor.Add(s.m.sessionCeiling() - 500*time.Millisecond) }
	_, err = s.redeemCode(t, code)
	assertOAuthErrorCode(t, err, "invalid_grant")
}

// Another replica may have verified the factor with a clock slightly ahead of this one.
func TestOpenIDReplicaClockSkew(t *testing.T) {
	s := newProviderSignIn(t)
	for _, tc := range []struct {
		name  string
		ahead time.Duration
		ok    bool
	}{{"within", 10 * time.Second, true}, {"beyond", 45 * time.Second, false}} {
		at := s.m.clock().Add(tc.ahead)
		sid, err := s.m.putSession(sessionRecord{
			Email: pwMember, Epoch: string(s.subject.SessionEpoch), Method: SessionMethodPassword,
			Anchor: at, Amr: auth.AmrPasswordOTP(), MfaAt: &at,
		})
		require.NoError(t, err)
		s.subject.SessionID = sid
		code, err := s.issue(t, tc.name)
		if !tc.ok {
			require.ErrorIs(t, err, ErrInvalidToken, tc.name)
			continue
		}
		require.NoError(t, err, tc.name)
		_, err = s.redeemCode(t, code)
		require.NoError(t, err, tc.name)
	}
}

// A store that does not answer is reported as a fault of the server. It is never a
// denial by the person, an expired sign-in or a missing second factor.
func TestOpenIDStoreFailures(t *testing.T) {
	down := errors.New("store unavailable")
	t.Run("code not saved", func(t *testing.T) {
		s := newProviderSignIn(t)
		codes := s.m.codesKV
		s.m.codesKV = &hookKV{KeyValue: codes, failCreate: down}
		_, err := s.issue(t, "kept")
		require.ErrorIs(t, err, down)
		s.m.codesKV = codes
		_, err = s.issue(t, "kept")
		require.NoError(t, err, "the nonce was spent on a code nobody received")
		before, err := codes.Keys()
		require.NoError(t, err)
		_, err = s.issue(t, "kept")
		require.Error(t, err)
		after, err := codes.Keys()
		require.NoError(t, err)
		require.ElementsMatch(t, before, after, "a refused request left a code behind")
	})
	t.Run("issue", func(t *testing.T) {
		s := newProviderSignIn(t)
		s.m.refreshKV = &hookKV{KeyValue: s.m.refreshKV, failCreate: down}
		u, err := s.approve(t, "issue", nil).Result().Location()
		require.NoError(t, err)
		require.Equal(t, "server_error", u.Query().Get("error"))
		require.Equal(t, "the-state", u.Query().Get("state"))
		require.Empty(t, u.Query().Get("code"))
	})
	t.Run("consent lookup", func(t *testing.T) {
		s := newProviderSignIn(t)
		w := s.approve(t, "lookup", func(url.Values) { s.m.codesKV = &hookKV{KeyValue: s.m.codesKV, failGet: down} })
		require.Equal(t, http.StatusServiceUnavailable, w.Code)
		require.Empty(t, w.Header().Get("Location"))
	})
	t.Run("session lookup", func(t *testing.T) {
		s := newProviderSignIn(t)
		login, err := s.m.completeSignIn(t.Context(), s.identity(t), auth.AmrPasswordOTP())
		require.NoError(t, err)
		sessions := s.m.refreshKV
		s.m.refreshKV = &hookKV{KeyValue: sessions, failGet: down}
		w := httptest.NewRecorder()
		renderPasswordConsent(w, httptest.NewRequest(http.MethodPost, AuthorizePath, nil), s.op,
			ParseAuthorizeParams(openIDRequest()), s.client, login)
		require.Equal(t, http.StatusServiceUnavailable, w.Code)
	})
	t.Run("consent not saved", func(t *testing.T) {
		s := newProviderSignIn(t)
		login, err := s.m.completeSignIn(t.Context(), s.identity(t), auth.AmrPasswordOTP())
		require.NoError(t, err)
		subject, err := s.m.IdentitySubject(login.IdentityToken)
		require.NoError(t, err)
		s.m.codesKV = &hookKV{KeyValue: s.m.codesKV, failCreate: down}
		w := httptest.NewRecorder()
		renderPasswordConsent(w, httptest.NewRequest(http.MethodPost, AuthorizePath, nil), s.op,
			ParseAuthorizeParams(openIDRequest()), s.client, login)
		require.Equal(t, http.StatusServiceUnavailable, w.Code)
		require.ErrorIs(t, s.m.sessionLive(subject.SessionID, pwMember), errSessionEnded, "an unusable session was left open")
	})
}

func (s *providerSignIn) identity(t *testing.T) *iam.Identity {
	t.Helper()
	id, err := s.store.IdentityByEmail(t.Context(), pwMember)
	require.NoError(t, err)
	return id
}

// The token route knows its one public client. It compares no password, never asks for
// one, and answers every other client alike.
func TestOpenIDTokenRoute(t *testing.T) {
	s := newProviderSignIn(t)
	// A second registration that the shared client lookup would accept.
	require.NoError(t, s.store.CreateOAuthClient(t.Context(), &iam.OAuthClient{
		ClientId: "second", RedirectURIs: []string{"https://second.example/cb"}, Scopes: []string{"openid"}, Enabled: true,
	}))
	mux := http.NewServeMux()
	require.NoError(t, s.m.RegisterProviderOpenID(t.Context(), mux, sessClient, sessRedirect))
	s.m.credentials = nil // any password compare now fails with server_error
	code, err := s.issue(t, "route")
	require.NoError(t, err)
	form := func(change func(url.Values)) url.Values {
		v := url.Values{
			"grant_type": {"authorization_code"}, "code": {code}, "code_verifier": {sessVerifier},
			"redirect_uri": {sessRedirect}, "client_id": {sessClient},
		}
		if change != nil {
			change(v)
		}
		return v
	}
	for name, tc := range map[string]struct {
		change func(url.Values)
		want   string
	}{
		"unknown client":     {func(v url.Values) { v.Set("client_id", "unknown") }, "invalid_client"},
		"second client":      {func(v url.Values) { v.Set("client_id", "second") }, "invalid_client"},
		"no client":          {func(v url.Values) { v.Del("client_id") }, "invalid_client"},
		"secret":             {func(v url.Values) { v.Set("client_secret", "guess") }, "invalid_request"},
		"empty secret":       {func(v url.Values) { v.Set("client_secret", "") }, "invalid_request"},
		"duplicate":          {func(v url.Values) { v.Add("code", "other") }, "invalid_request"},
		"scope":              {func(v url.Values) { v.Set("scope", "read-only") }, "invalid_request"},
		"no grant type":      {func(v url.Values) { v.Del("grant_type") }, "invalid_request"},
		"refresh":            {func(v url.Values) { v.Set("grant_type", "refresh_token"); v.Set("refresh_token", "x") }, "unsupported_grant_type"},
		"client credentials": {func(v url.Values) { v.Set("grant_type", "client_credentials") }, "unsupported_grant_type"},
	} {
		w := postForm(mux, form(tc.change))
		assertOAuthError(t, w, tc.want)
		require.Equal(t, 400, w.Code, name)
		require.Empty(t, w.Header().Get("WWW-Authenticate"), name)
	}
	for _, authorization := range []string{"Basic " + base64.StdEncoding.EncodeToString([]byte(sessClient+":")), "Bearer token"} {
		r := httptest.NewRequest(http.MethodPost, TokenPath, strings.NewReader(form(nil).Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Authorization", authorization)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		assertOAuthError(t, w, "invalid_request")
		require.Empty(t, w.Header().Get("WWW-Authenticate"))
	}

	require.Equal(t, 200, postForm(mux, form(nil)).Code, "no refusal above spent the code")

	// The authorization route is pinned to the same client, though the second one is valid.
	v := openIDRequest()
	v.Set("client_id", "second")
	v.Set("redirect_uri", "https://second.example/cb")
	got := getAuthorize(s.op, v)
	require.Equal(t, http.StatusBadRequest, got.Code)
	require.Empty(t, got.Header().Get("Location"))
}

// A bearer beside an otherwise valid consent is refused, not ignored.
func TestOpenIDConsentTakesNoBearer(t *testing.T) {
	s := newProviderSignIn(t)
	w := s.approve(t, "bearer", func(v url.Values) { v.Set("identity_token", "token") })
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Empty(t, w.Header().Get("Location"))
	require.Equal(t, http.StatusFound, s.approve(t, "plain", nil).Code)
}

// The realm's accounts are its own. A link to an external identity provider does not stop
// a person signing in with their own password and second factor, while a session that came
// through that provider is still refused.
func TestOpenIDLinkedAccount(t *testing.T) {
	s := newProviderSignIn(t)
	id := s.identity(t)
	conn := &iam.IdpConnection{Token: "external", Name: "External", Issuer: "https://idp.example", ClientID: "dc", Enabled: true}
	require.NoError(t, s.m.db.DB(t.Context()).Create(conn).Error)
	require.NoError(t, s.store.CreateIdentityLink(t.Context(), &iam.IdentityLink{
		IdentityID: id.ID, ConnectionID: conn.ID, Subject: "external-subject",
	}))
	links, err := s.store.LinksForIdentity(t.Context(), id.ID)
	require.NoError(t, err)
	require.Len(t, links, 1)
	code, err := s.issue(t, "linked")
	require.NoError(t, err)
	_, err = s.redeemCode(t, code)
	require.NoError(t, err)

	at := s.m.clock()
	s.subject.SessionID, err = s.m.putSession(sessionRecord{
		Email: pwMember, Epoch: string(s.subject.SessionEpoch), Method: SessionMethodSso, Anchor: at, Amr: auth.AmrPasswordOTP(), MfaAt: &at,
	})
	require.NoError(t, err)
	_, err = s.issue(t, "through the link")
	require.ErrorIs(t, err, ErrInvalidToken)
}
