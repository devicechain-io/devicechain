// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package identity

import (
	"crypto/rsa"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-user-management/admin"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
)

const consoleIssuer = "https://as.example.com/api/user-management"

func TestOpenIDDiscovery(t *testing.T) {
	mux := http.NewServeMux()
	registerOpenIDDiscovery(mux, consoleIssuer)
	for _, path := range []string{"/.well-known/openid-configuration", "/api/user-management/.well-known/openid-configuration"} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		require.Equal(t, 200, w.Code)
		require.Equal(t, "application/json", w.Header().Get("Content-Type"))
		require.JSONEq(t, `{
			"issuer":"https://as.example.com/api/user-management",
			"authorization_endpoint":"https://as.example.com/api/user-management/oauth/authorize",
			"token_endpoint":"https://as.example.com/api/user-management/oauth/token",
			"userinfo_endpoint":"https://as.example.com/api/user-management/oauth/userinfo",
			"jwks_uri":"https://as.example.com/api/user-management/oauth/jwks",
			"scopes_supported":["openid"],"response_types_supported":["code"],
			"response_modes_supported":["query"],"grant_types_supported":["authorization_code"],
			"token_endpoint_auth_methods_supported":["none"],
			"code_challenge_methods_supported":["S256"],"subject_types_supported":["public"],
			"id_token_signing_alg_values_supported":["RS256"],
			"claims_supported":["iss","sub","aud","iat","exp","nonce","auth_time","amr","sep","sid","dc_principal","mfa_time"]
		}`, w.Body.String())
		w = httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("POST", path, nil))
		require.Equal(t, 405, w.Code)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", MetadataPathFor(consoleIssuer), nil))
	require.Equal(t, http.StatusNotFound, w.Code)
}

func openIDRequest() url.Values {
	v := validParams()
	v.Set("client_id", sessClient)
	v.Set("redirect_uri", sessRedirect)
	v.Set("code_challenge", pkceChallenge(sessVerifier))
	v.Set("scope", "openid")
	v.Set("nonce", "Case-Sensitive_27.A")
	return v
}

func TestOpenIDRequestRestrictions(t *testing.T) {
	e := newMfaEnv(t)
	svc, _ := configureOpenID(t, e.sessionEnv)
	refused := func(v url.Values, reason string) {
		t.Helper()
		w := getAuthorize(svc, v)
		require.Equal(t, 302, w.Code)
		u, err := w.Result().Location()
		require.NoError(t, err)
		require.Equal(t, reason, u.Query().Get("error"))
		require.Equal(t, "the-state", u.Query().Get("state"))
	}
	for _, values := range [][]string{nil, {""}, {" "}, {"a", "b"}, {"a\r"}, {strings.Repeat("x", 513)}} {
		v := openIDRequest()
		v["nonce"] = values
		refused(v, "invalid_request")
	}
	v := openIDRequest()
	v.Set("scope", "read-only openid")
	refused(v, "invalid_scope")
	v = openIDRequest()
	v.Set("resource", "https://mcp.example.com")
	refused(v, "invalid_target")
	v = openIDRequest()
	v.Set("code_challenge_method", "plain")
	refused(v, "invalid_request")
	v = openIDRequest()
	v.Set("scope", "read-only")
	refused(v, "invalid_scope")
}

func configureOpenID(t *testing.T, e *sessionEnv) (*providerIssuer, *iam.OAuthClient) {
	t.Helper()
	m := e.m
	m.providerOnly = true
	m.issuerUrl, m.issuerName = consoleIssuer, consoleIssuer
	m.applyKeys(&signingKeySet{active: e.key, publicKeys: []*rsa.PublicKey{&e.key.PublicKey}})
	m.lastFollowAttempt = time.Now()
	client, err := m.ResolveAuthorizeClient(t.Context(), sessClient, sessRedirect)
	require.NoError(t, err)
	client.Scopes = []string{"openid"}
	require.NoError(t, e.store.UpdateOAuthClient(t.Context(), client))
	return &providerIssuer{Manager: m, clientID: sessClient, callback: sessRedirect}, client
}

func postProvider(h http.Handler, form url.Values, cookie *http.Cookie) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, AuthorizePath, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://as.example.com")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

// Drive an account with no memberships through password, MFA, consent and
// code exchange against the real store and JetStream, then verify with JWKS.
func TestOpenIDConsoleSignIn(t *testing.T) {
	e := newMfaEnv(t)
	m := e.m
	op, client := configureOpenID(t, e.sessionEnv)
	mux := http.NewServeMux()
	require.NoError(t, m.RegisterProviderOpenID(t.Context(), mux, sessClient, sessRedirect))
	_, err := e.admin.CreateIdentity(t.Context(), admin.CreateIdentityInput{Email: pwMember, Password: "pw-1", Enabled: true})
	require.NoError(t, err)
	_, recovery := e.enroll(t, pwMember, "pw-1")
	v := openIDRequest()
	const hidden = `name="nonce" value="Case-Sensitive_27.A"`
	entry := httptest.NewRecorder()
	mux.ServeHTTP(entry, httptest.NewRequest("GET", AuthorizePath+"?"+v.Encode(), nil))
	require.Contains(t, entry.Body.String(), hidden)
	v.Set("step", "login")
	v.Set("email", pwMember)
	v.Set("password", "pw-1")
	page := postProvider(mux, v, nil).Body.String()
	require.Contains(t, page, hidden)
	challenge := challengeField.FindStringSubmatch(page)
	require.Len(t, challenge, 2)
	v = openIDRequest()
	v.Set("step", "mfa")
	v.Set("challenge", challenge[1])
	v.Set("code", recovery[0])
	consent := postProvider(mux, v, nil)
	page = consent.Body.String()
	require.Contains(t, page, hidden)
	require.NotContains(t, page, `name="tenant"`)
	require.NotContains(t, page, "identity_token")
	field := regexp.MustCompile(`name="continuation" value="([^"]+)"`).FindStringSubmatch(page)
	require.Len(t, field, 2)
	cookies := consent.Result().Cookies()
	require.Len(t, cookies, 1)
	cookie := cookies[0]
	require.True(t, cookie.Secure && cookie.HttpOnly && cookie.SameSite == http.SameSiteStrictMode)
	v = openIDRequest()
	v.Set("step", "consent")
	v.Set("action", "allow")
	v.Set("continuation", field[1])
	require.Equal(t, 400, postProvider(mux, v, nil).Code)
	require.Equal(t, 400, postProvider(mux, v, &http.Cookie{Name: cookie.Name, Value: "wrong"}).Code)
	u, err := postProvider(mux, v, cookie).Result().Location()
	require.NoError(t, err)
	require.Equal(t, "the-state", u.Query().Get("state"))
	require.NotEmpty(t, u.Query().Get("code"))
	require.False(t, u.Query().Has("nonce"))

	require.Equal(t, 400, postProvider(mux, v, cookie).Code, "spent consent")
	entryCode, err := m.codesKV.Get(u.Query().Get("code"))
	require.NoError(t, err)
	var rec AuthorizationCode
	require.NoError(t, json.Unmarshal(entryCode.Value(), &rec))
	session, err := m.loadSession(rec.SessionID, rec.Email)
	require.NoError(t, err)
	require.NotNil(t, session.MfaAt)
	exchange := mux
	form := url.Values{
		"grant_type": {"authorization_code"}, "code": {u.Query().Get("code")}, "code_verifier": {sessVerifier},
		"redirect_uri": {sessRedirect}, "client_id": {sessClient}, "nonce": {"replacement"},
	}
	w := postForm(exchange, form)
	require.Equal(t, 200, w.Code, w.Body.String())
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	var body map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Equal(t, "openid", body["scope"])
	require.Equal(t, "Bearer", body["token_type"])
	require.NotContains(t, body, "refresh_token")
	require.NotEmpty(t, body["id_token"])
	require.NotEmpty(t, body["access_token"])
	raw, access := body["id_token"].(string), body["access_token"].(string)
	data, err := m.JWKS(t.Context())
	require.NoError(t, err)
	keys, err := auth.ParseJWKS(data)
	require.NoError(t, err)
	require.Len(t, keys.Keys, 1)
	token, err := jwt.Parse(raw, func(tok *jwt.Token) (any, error) {
		require.Equal(t, keys.Keys[0].Kid, tok.Header["kid"])
		return keys.Keys[0].PublicKey()
	}, jwt.WithValidMethods([]string{"RS256"}), jwt.WithIssuer(consoleIssuer),
		jwt.WithAudience(sessClient), jwt.WithExpirationRequired())
	require.NoError(t, err)
	c := token.Claims.(jwt.MapClaims)
	require.Equal(t, sessClient, c["aud"])
	require.Equal(t, v.Get("nonce"), c["nonce"])
	require.Equal(t, []any{"pwd", "mfa"}, c["amr"])
	require.Positive(t, c["auth_time"])
	require.Regexp(t, "^[a-f0-9]{64}$", c["sub"])
	require.InDelta(t, time.Now().Unix(), c["iat"], 10)
	require.Equal(t, float64(60), c["exp"].(float64)-c["iat"].(float64))
	require.Equal(t, float64(60), body["expires_in"])
	require.Len(t, c, 12, "only the advertised claims")
	require.Equal(t, pwMember, c["dc_principal"])
	require.Equal(t, string(e.rowEpoch(t, pwMember)), c["sep"])
	require.Equal(t, string(rec.SessionID), c["sid"])
	require.Equal(t, float64(session.MfaAt.Unix()), c["mfa_time"])
	standing, err := m.IdentitySessionStanding(t.Context(), []IdentitySession{{Principal: pwMember, Sid: c["sid"].(string)}})
	require.NoError(t, err)
	require.True(t, standing[0].Qualifies)
	require.Equal(t, auth.IdentityIncarnation(auth.SessionEpoch(c["sep"].(string))), standing[0].Incarnation)
	for _, credential := range []string{raw, access} {
		_, err = m.Validator().Validate(credential)
		require.Error(t, err)
		_, err = m.Validator().ValidateIdentity(credential)
		require.Error(t, err)
		_, err = m.Validator().ValidateRefresh(credential)
		require.Error(t, err)
	}
	info := mux
	require.JSONEq(t, `{"sub":"`+c["sub"].(string)+`"}`, getUserinfo(info, access).Body.String())
	for _, other := range []string{raw, access + "broken"} {
		require.Equal(t, 401, getUserinfo(info, other).Code)
	}
	assertOAuthError(t, postForm(exchange, form), "invalid_grant")
	// A new authorization with a live subject must still lose to the nonce
	// marker, independently of the spent code and consent continuation.
	subject := IdentitySubject{Email: rec.Email, SessionID: rec.SessionID, SessionEpoch: rec.SessionEpoch}
	code, err := op.IssueAuthorizationCode(t.Context(), client, ParseAuthorizeParams(v), subject, "")
	var replay *authorizeRedirectError
	require.ErrorAs(t, err, &replay)
	require.Equal(t, "invalid_request", replay.Code)
	require.Empty(t, code)
}

func TestOpenIDCodeBindings(t *testing.T) {
	ctx := t.Context()
	e := newMfaEnv(t)
	op, client := configureOpenID(t, e.sessionEnv)
	_, err := e.admin.CreateIdentity(ctx, admin.CreateIdentityInput{Email: pwMember, Password: "pw-1", Enabled: true})
	require.NoError(t, err)
	_, recovery := e.enroll(t, pwMember, "pw-1")
	login, err := e.m.VerifyMfa(ctx, e.challenge(t, pwMember, "pw-1").Challenge, recovery[0], "203.0.113.5")
	require.NoError(t, err)
	subject, err := e.m.IdentitySubject(login.IdentityToken)
	require.NoError(t, err)
	redeem := func(code string) (*OAuthTokens, error) {
		return op.RedeemAuthorizationCode(ctx, code, sessClient, sessRedirect, sessVerifier, nil)
	}
	p := ParseAuthorizeParams(openIDRequest())
	issue := func(nonce string) string {
		t.Helper()
		p.Nonce = nonce
		code, err := op.IssueAuthorizationCode(ctx, client, p, subject, "")
		require.NoError(t, err)
		return code
	}
	_, err = op.RedeemAuthorizationCode(ctx, issue("pkce"), sessClient, sessRedirect, "wrong", nil)
	assertOAuthErrorCode(t, err, "invalid_grant")
	_, err = op.RedeemAuthorizationCode(ctx, issue("client"), "other", sessRedirect, sessVerifier, nil)
	assertOAuthErrorCode(t, err, "invalid_grant")
	_, err = op.RedeemAuthorizationCode(ctx, issue("redirect"), sessClient, "https://other.example", sessVerifier, nil)
	assertOAuthErrorCode(t, err, "invalid_grant")
	_, err = op.RedeemAuthorizationCode(ctx, issue("resource"), sessClient, sessRedirect, sessVerifier, []string{"https://mcp.example.com"})
	assertOAuthErrorCode(t, err, "invalid_target")

	code := issue("missing")
	entry, err := e.m.codesKV.Get(code)
	require.NoError(t, err)
	var rec AuthorizationCode
	require.NoError(t, json.Unmarshal(entry.Value(), &rec))
	require.Equal(t, "oidc", rec.Kind)
	rec.Nonce = ""
	require.NoError(t, e.m.saveCode("missing-nonce", rec))
	_, err = redeem("missing-nonce")
	assertOAuthErrorCode(t, err, "invalid_grant")

	code = issue("revoked-client")
	client.Scopes = []string{"read-only"}
	require.NoError(t, e.store.UpdateOAuthClient(ctx, client))
	_, err = redeem(code)
	assertOAuthErrorCode(t, err, "invalid_grant")
	client.Scopes = []string{"openid"}
	require.NoError(t, e.store.UpdateOAuthClient(ctx, client))

	store := e.m.refreshKV
	e.m.refreshKV = &hookKV{KeyValue: store, failCreate: errors.New("unavailable")}
	p.Nonce = "unavailable"
	got, err := op.IssueAuthorizationCode(ctx, client, p, subject, "")
	require.Error(t, err)
	require.Empty(t, got)
	e.m.refreshKV = store

	code = issue("signer")
	e.m.activeKey = nil
	_, err = redeem(code)
	assertOAuthErrorCode(t, err, "server_error")
	e.m.activeKey = e.key

	t.Run("wrong incarnation", func(t *testing.T) {
		rec.Nonce = "valid"
		rec.SessionEpoch = "another-epoch"
		require.NoError(t, e.m.saveCode("wrong-epoch", rec))
		_, err := redeem("wrong-epoch")
		assertOAuthErrorCode(t, err, "invalid_grant")
	})

	t.Run("revoked session", func(t *testing.T) {
		code := issue("revoked-session")
		require.NoError(t, e.m.Logout(ctx, login.IdentityToken))
		_, err := redeem(code)
		assertOAuthErrorCode(t, err, "invalid_grant")
		p.Nonce = "ended"
		_, err = op.IssueAuthorizationCode(ctx, client, p, subject, "")
		require.ErrorIs(t, err, ErrInvalidToken)
	})
}

func TestOpenIDRefusesTenantCredentials(t *testing.T) {
	ctx := t.Context()
	e := newMfaEnv(t)
	op, client := configureOpenID(t, e.sessionEnv)
	p := ParseAuthorizeParams(openIDRequest())
	for _, method := range []string{SessionMethodSso, SessionMethodPassword} {
		id := &iam.Identity{Email: method + "@example.com", Enabled: true, PasswordFromInvitation: method == SessionMethodPassword}
		require.NoError(t, e.store.CreateIdentity(ctx, id))
		at := time.Now()
		sid, err := e.m.putSession(sessionRecord{
			Email: id.Email, Epoch: id.SessionEpoch, Method: method, Anchor: at, Amr: auth.AmrPasswordOTP(), MfaAt: &at,
		})
		require.NoError(t, err)
		subject := IdentitySubject{Email: id.Email, SessionID: sid, SessionEpoch: auth.SessionEpoch(id.SessionEpoch)}
		_, err = op.IssueAuthorizationCode(ctx, client, p, subject, "")
		require.ErrorIs(t, err, ErrInvalidToken)
	}
}

// TOTP confirmation starts a fresh session under the rotated epoch. Exercise
// that real OTP proof separately from the recovery-code browser sign-in.
func TestOpenIDAuthenticatorSession(t *testing.T) {
	ctx := t.Context()
	e := newMfaEnv(t)
	op, client := configureOpenID(t, e.sessionEnv)
	_, err := e.admin.CreateIdentity(ctx, admin.CreateIdentityInput{Email: pwMember, Password: "pw-1", Enabled: true})
	require.NoError(t, err)
	before := e.rowEpoch(t, pwMember)
	confirmed, _ := enrollForMfaSessionRace(t, e.m, pwMember, "pw-1")
	subject, err := e.m.IdentitySubject(confirmed.Auth.IdentityToken)
	require.NoError(t, err)
	require.NotEqual(t, before, subject.SessionEpoch)
	p := ParseAuthorizeParams(openIDRequest())
	code, err := op.IssueAuthorizationCode(ctx, client, p, subject, "")
	require.NoError(t, err)
	tokens, err := op.RedeemAuthorizationCode(ctx, code, sessClient, sessRedirect, sessVerifier, nil)
	require.NoError(t, err)
	token, err := jwt.Parse(tokens.IDToken, func(*jwt.Token) (any, error) { return &e.key.PublicKey, nil },
		jwt.WithValidMethods([]string{"RS256"}), jwt.WithIssuer(consoleIssuer), jwt.WithAudience(sessClient))
	require.NoError(t, err)
	claims := token.Claims.(jwt.MapClaims)
	require.Equal(t, []any{"pwd", "otp", "mfa"}, claims["amr"])
	require.Equal(t, string(subject.SessionEpoch), claims["sep"])
	require.Equal(t, string(subject.SessionID), claims["sid"])
	require.Less(t, claims["mfa_time"], claims["iat"])
	require.Equal(t, 401, getUserinfo(UserinfoHandler(op.validateUserinfo, nil), confirmed.Auth.IdentityToken).Code)
}

func TestOpenIDRequiresMFA(t *testing.T) {
	ctx := t.Context()
	e := newMfaEnv(t)
	op, client := configureOpenID(t, e.sessionEnv)
	_, err := e.admin.CreateIdentity(ctx, admin.CreateIdentityInput{Email: pwMember, Password: "pw-1", Enabled: true})
	require.NoError(t, err)
	v := openIDRequest()
	v.Set("step", "login")
	v.Set("email", pwMember)
	v.Set("password", "pw-1")
	w := postProvider(AuthorizeHandler(op), v, nil)
	require.Equal(t, http.StatusForbidden, w.Code)
	require.NotContains(t, w.Body.String(), "continuation")
	require.NotContains(t, w.Body.String(), "identity_token")

	anchor := time.Now().UTC().Add(-time.Minute)
	at := anchor.Add(30 * time.Second)
	future := time.Now().Add(time.Hour)
	p := ParseAuthorizeParams(v)
	for _, tc := range []struct {
		name string
		amr  []string
		when *time.Time
	}{
		{"password only", auth.AmrPasswordOnly(), nil},
		{"unsubstantiated time", auth.AmrPasswordOnly(), &at},
		{"no time", auth.AmrPasswordOTP(), nil},
		{"future time", auth.AmrPasswordOTP(), &future},
		{"missing mfa", []string{"pwd", "otp"}, &at},
		{"missing otp and password", []string{"mfa"}, &at},
		{"verified", auth.AmrPasswordOTP(), &at},
	} {
		t.Run(tc.name, func(t *testing.T) {
			epoch := e.rowEpoch(t, pwMember)
			sid, err := e.m.putSession(sessionRecord{
				Email: pwMember, Epoch: string(epoch), Method: SessionMethodPassword,
				Anchor: anchor, Amr: tc.amr, MfaAt: tc.when,
			})
			require.NoError(t, err)
			subject := IdentitySubject{Email: pwMember, SessionEpoch: epoch, SessionID: sid}
			p.Nonce = tc.name
			code, err := op.IssueAuthorizationCode(ctx, client, p, subject, "")
			if tc.name != "verified" {
				require.ErrorIs(t, err, ErrInvalidToken)
				require.Empty(t, code)
				return
			}
			require.NoError(t, err)
			tokens, err := op.RedeemAuthorizationCode(ctx, code, sessClient, sessRedirect, sessVerifier, nil)
			require.NoError(t, err)
			token, err := jwt.Parse(tokens.IDToken, func(*jwt.Token) (any, error) { return &e.key.PublicKey, nil },
				jwt.WithValidMethods([]string{"RS256"}), jwt.WithIssuer(consoleIssuer), jwt.WithAudience(sessClient))
			require.NoError(t, err)
			claims := token.Claims.(jwt.MapClaims)
			require.Equal(t, []any{"pwd", "otp", "mfa"}, claims["amr"])
			require.Equal(t, float64(at.Unix()), claims["mfa_time"])
			require.Equal(t, float64(anchor.Unix()), claims["auth_time"])
			require.NotEqual(t, claims["iat"], claims["mfa_time"])
		})
	}
}

func TestOpenIDProfileOff(t *testing.T) {
	ctx := t.Context()
	e := newMfaEnv(t)
	e.createMember(t, pwMember, "pw-1")
	identity, _ := e.login(t, pwMember, "pw-1")
	legacy := e.oauthSession(t, identity)
	require.Empty(t, legacy.IDToken)
	require.NotEmpty(t, legacy.RefreshToken)
	require.Equal(t, 200, getUserinfo(UserinfoHandler(e.m.Validator().Validate, nil), legacy.AccessToken).Code)
	claims, err := e.m.Validator().Validate(legacy.AccessToken)
	require.NoError(t, err)
	require.Nil(t, claims.MfaTime)

	// Even an exact login registration and a configured HTTPS OAuth issuer
	// cannot opt an instance in. An OIDC code from an overlapping pod dies.
	op, client := configureOpenID(t, e.sessionEnv)
	mux := http.NewServeMux()
	RegisterMetadataHandlers(mux, consoleIssuer)
	e.m.providerOnly = false
	require.Error(t, e.m.RegisterProviderOpenID(ctx, mux, sessClient, sessRedirect))
	for _, path := range []string{OpenIDPath, "/api/user-management" + OpenIDPath, AuthorizePath, TokenPath, UserinfoPath} {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		require.Equal(t, 404, w.Code, path)
	}
	p := ParseAuthorizeParams(openIDRequest())
	_, err = e.m.ValidateAuthorize(client, p)
	require.Error(t, err)
	require.NoError(t, e.m.saveCode("other-kind", AuthorizationCode{
		Kind: openIDCodeKind, ClientId: sessClient, RedirectURI: sessRedirect, CodeChallenge: p.CodeChallenge, Scope: openIDScope,
	}))
	_, err = e.redeem("other-kind")
	assertOAuthErrorCode(t, err, "invalid_grant")
	_, err = op.validateUserinfo(legacy.AccessToken)
	require.Error(t, err)
}

func TestOpenIDProviderRegistration(t *testing.T) {
	ctx := t.Context()
	e := newMfaEnv(t)
	op, client := configureOpenID(t, e.sessionEnv)
	mux := http.NewServeMux()
	register := func() error {
		return e.m.RegisterProviderOpenID(ctx, mux, sessClient, sessRedirect)
	}
	client.Scopes = []string{"openid", "read-only"}
	require.NoError(t, e.store.UpdateOAuthClient(ctx, client))
	require.Error(t, register())
	client.Scopes = []string{"openid"}
	client.RedirectURIs = []string{sessRedirect, "https://another.example/cb"}
	require.NoError(t, e.store.UpdateOAuthClient(ctx, client))
	require.Error(t, register())
	client.RedirectURIs = []string{sessRedirect}
	require.NoError(t, e.store.UpdateOAuthClient(ctx, client))
	require.NoError(t, e.store.SetOAuthClientSecretHash(ctx, client, "secret"))
	require.Error(t, register())
	require.NoError(t, e.store.SetOAuthClientSecretHash(ctx, client, ""))
	require.NoError(t, register())
	for _, grant := range []string{"refresh_token", "client_credentials"} {
		assertOAuthError(t, postForm(mux, url.Values{"grant_type": {grant}}), "unsupported_grant_type")
	}
	for _, key := range []string{"client_id", "redirect_uri"} {
		v := openIDRequest()
		v.Set(key, "other")
		w := getAuthorize(op, v)
		require.Equal(t, http.StatusBadRequest, w.Code)
		require.Empty(t, w.Header().Get("Location"))
	}
}

// Every account here has real password and factor evidence, so each refusal comes
// from instance authority and not from a missing sign-in.
func TestOpenIDRefusesInstanceAuthority(t *testing.T) {
	ctx := t.Context()
	e := newMfaEnv(t)
	op, client := configureOpenID(t, e.sessionEnv)
	require.NoError(t, e.store.EnsureRole(ctx, iam.ScopeSystem, "operator", "Operator", []string{"tenant:read"}))
	for name, grant := range map[string]func(email string) error{
		"membership": func(email string) error {
			_, err := e.admin.AddMembership(ctx, email, "acme", nil)
			return err
		},
		"system role": func(email string) error {
			_, err := e.admin.SetSystemRoles(ctx, email, []string{"operator"})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			email := strings.ReplaceAll(name, " ", "-") + "@example.com"
			_, err := e.admin.CreateIdentity(ctx, admin.CreateIdentityInput{Email: email, Password: "pw-1", Enabled: true})
			require.NoError(t, err)
			confirmed, _ := enrollForMfaSessionRace(t, e.m, email, "pw-1")
			subject, err := e.m.IdentitySubject(confirmed.Auth.IdentityToken)
			require.NoError(t, err)
			p := ParseAuthorizeParams(openIDRequest())
			p.Nonce = name
			code, err := op.IssueAuthorizationCode(ctx, client, p, subject, "")
			require.NoError(t, err, "the account signs in before it holds instance authority")
			require.NoError(t, grant(email))
			// A role change may also end the session. Put the same evidence back under
			// the current epoch, so that only the authority differs.
			at := time.Now().Add(-time.Second)
			epoch := e.rowEpoch(t, email)
			sid, err := e.m.putSession(sessionRecord{
				Email: email, Epoch: string(epoch), Method: SessionMethodPassword, Anchor: at, Amr: auth.AmrPasswordOTP(), MfaAt: &at,
			})
			require.NoError(t, err)
			subject = IdentitySubject{Email: email, SessionID: sid, SessionEpoch: epoch}
			_, err = op.RedeemAuthorizationCode(ctx, code, sessClient, sessRedirect, sessVerifier, nil)
			assertOAuthErrorCode(t, err, "invalid_grant")
			p.Nonce = name + " after"
			_, err = op.IssueAuthorizationCode(ctx, client, p, subject, "")
			require.ErrorIs(t, err, ErrInvalidToken)
		})
	}
}

// An account deleted and created again under the same sign-in name is a different
// account: an outstanding code dies with the first one, and the new one signs in
// under a new subject and a new incarnation.
func TestOpenIDRecreatedAccount(t *testing.T) {
	ctx := t.Context()
	e := newMfaEnv(t)
	op, client := configureOpenID(t, e.sessionEnv)
	e.admin.SetSecretStore(e.m.secrets)
	signIn := func(nonce string) (code string) {
		t.Helper()
		_, err := e.admin.CreateIdentity(ctx, admin.CreateIdentityInput{Email: pwMember, Password: "pw-1", Enabled: true})
		require.NoError(t, err)
		confirmed, _ := enrollForMfaSessionRace(t, e.m, pwMember, "pw-1")
		subject, err := e.m.IdentitySubject(confirmed.Auth.IdentityToken)
		require.NoError(t, err)
		p := ParseAuthorizeParams(openIDRequest())
		p.Nonce = nonce
		code, err = op.IssueAuthorizationCode(ctx, client, p, subject, "")
		require.NoError(t, err)
		return code
	}
	claims := func(code string) jwt.MapClaims {
		t.Helper()
		tokens, err := op.RedeemAuthorizationCode(ctx, code, sessClient, sessRedirect, sessVerifier, nil)
		require.NoError(t, err)
		c := jwt.MapClaims{}
		_, err = jwt.ParseWithClaims(tokens.IDToken, c, func(*jwt.Token) (any, error) { return &e.key.PublicKey, nil })
		require.NoError(t, err)
		return c
	}
	first := claims(signIn("first"))
	_, err := e.admin.DeleteIdentity(ctx, pwMember)
	require.NoError(t, err)
	outstanding := signIn("outstanding")
	_, err = e.admin.DeleteIdentity(ctx, pwMember)
	require.NoError(t, err)
	second := claims(signIn("second"))
	_, err = op.RedeemAuthorizationCode(ctx, outstanding, sessClient, sessRedirect, sessVerifier, nil)
	assertOAuthErrorCode(t, err, "invalid_grant")
	require.Equal(t, first["dc_principal"], second["dc_principal"])
	for _, claim := range []string{"sub", "sep", "sid"} {
		require.NotEqual(t, first[claim], second[claim], claim)
	}
}

// A managed instance's credentials never work at the provider, even when that
// instance's token names the provider's issuer, client and key ID. Only the key differs.
func TestOpenIDRefusesManagedInstanceTokens(t *testing.T) {
	e := newMfaEnv(t)
	op, _ := configureOpenID(t, e.sessionEnv)
	managed, err := auth.GenerateKeyPair()
	require.NoError(t, err)
	sign := func(key *rsa.PrivateKey, typ, issuer string) string {
		token := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{
			"iss": issuer, "sub": "account", "typ": typ, "scope": "openid", "client_id": sessClient,
			"sep": "epoch", "sid": "11c05b88-96cd-4b5a-a301-f5febaf1c8b1", "email": pwMember,
			"iat": time.Now().Unix(), "exp": time.Now().Add(time.Minute).Unix(),
		})
		token.Header["kid"] = auth.Thumbprint(&e.key.PublicKey)
		raw, err := token.SignedString(key)
		require.NoError(t, err)
		return raw
	}
	info := UserinfoHandler(op.validateUserinfo, nil)
	require.Equal(t, 200, getUserinfo(info, sign(e.key, userinfoType, consoleIssuer)).Code, "the provider's own credential")
	require.Equal(t, 401, getUserinfo(info, sign(managed, userinfoType, consoleIssuer)).Code, "another key")
	require.Equal(t, 401, getUserinfo(info, sign(e.key, userinfoType, "https://managed.example.com")).Code, "another issuer")

	require.Equal(t, 401, getUserinfo(info, sign(e.key, auth.TokenTypeAccess, consoleIssuer)).Code, "another credential type")

	_, err = e.m.IdentitySubject(sign(e.key, auth.TokenTypeIdentity, consoleIssuer))
	require.NoError(t, err, "the provider's own identity token")
	foreign := sign(managed, auth.TokenTypeIdentity, consoleIssuer)
	_, err = e.m.IdentitySubject(foreign)
	require.Error(t, err)

	// The consent step takes no bearer at all, so a token has nowhere to go.
	v := openIDRequest()
	v.Set("step", "consent")
	v.Set("action", "allow")
	v.Set("identity_token", foreign)
	w := postProvider(AuthorizeHandler(op), v, nil)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Empty(t, w.Header().Get("Location"))
}

// Racing replicas share only the stores. One nonce yields one code, and one code
// yields one set of tokens.
func TestOpenIDRacingReplays(t *testing.T) {
	ctx := t.Context()
	e := newMfaEnv(t)
	op, client := configureOpenID(t, e.sessionEnv)
	_, err := e.admin.CreateIdentity(ctx, admin.CreateIdentityInput{Email: pwMember, Password: "pw-1", Enabled: true})
	require.NoError(t, err)
	confirmed, _ := enrollForMfaSessionRace(t, e.m, pwMember, "pw-1")
	subject, err := e.m.IdentitySubject(confirmed.Auth.IdentityToken)
	require.NoError(t, err)
	// The in-memory database exists per connection, so the racers share one. They still
	// interleave at the code and nonce stores, where the claims are made.
	pool, err := e.db().DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	race := func(attempt func() (string, error)) (won []string) {
		var wg sync.WaitGroup
		var mu sync.Mutex
		start := make(chan struct{})
		for range 8 {
			wg.Go(func() {
				<-start
				if got, err := attempt(); err == nil {
					mu.Lock()
					won = append(won, got)
					mu.Unlock()
				} else {
					t.Logf("refused: %v", err)
				}
			})
		}
		close(start)
		wg.Wait()
		return won
	}
	codes := race(func() (string, error) {
		return op.IssueAuthorizationCode(ctx, client, ParseAuthorizeParams(openIDRequest()), subject, "")
	})
	require.Len(t, codes, 1)
	require.Len(t, race(func() (string, error) {
		tokens, err := op.RedeemAuthorizationCode(ctx, codes[0], sessClient, sessRedirect, sessVerifier, nil)
		if err != nil {
			return "", err
		}
		return tokens.IDToken, nil
	}), 1)
}

// The sign-in forms accept only their own origin, and a consent approves only the
// request the person was shown.
func TestOpenIDFormDefences(t *testing.T) {
	ctx := t.Context()
	e := newMfaEnv(t)
	op, _ := configureOpenID(t, e.sessionEnv)
	_, err := e.admin.CreateIdentity(ctx, admin.CreateIdentityInput{Email: pwMember, Password: "pw-1", Enabled: true})
	require.NoError(t, err)
	confirmed, _ := enrollForMfaSessionRace(t, e.m, pwMember, "pw-1")
	subject, err := e.m.IdentitySubject(confirmed.Auth.IdentityToken)
	require.NoError(t, err)
	const origin = "https://as.example.com"
	approve := func(handle, from string, change func(url.Values)) *httptest.ResponseRecorder {
		t.Helper()
		v := openIDRequest()
		v.Set("nonce", handle)
		data, err := json.Marshal(providerConsent{Params: ParseAuthorizeParams(v), Subject: subject})
		require.NoError(t, err)
		_, err = e.m.codesKV.Create(consentKey("browser", handle), data)
		require.NoError(t, err)
		v.Set("step", "consent")
		v.Set("action", "allow")
		v.Set("continuation", handle)
		change(v)
		r := httptest.NewRequest(http.MethodPost, AuthorizePath, strings.NewReader(v.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if from != "" {
			r.Header.Set("Origin", from)
		}
		r.AddCookie(&http.Cookie{Name: consentCookie, Value: "browser"})
		w := httptest.NewRecorder()
		AuthorizeHandler(op).ServeHTTP(w, r)
		return w
	}
	same := func(url.Values) {}
	w := approve("approved", origin, same)
	require.Equal(t, http.StatusFound, w.Code)
	require.Contains(t, w.Header().Get("Location"), "code=")
	for i, from := range []string{"", "null", "https://evil.example", "http://as.example.com", origin + ".evil.example"} {
		require.Equal(t, 400, approve("origin-"+string(rune('a'+i)), from, same).Code, "origin %q", from)
	}
	for name, change := range map[string]func(url.Values){
		"state":     func(v url.Values) { v.Set("state", "replaced") },
		"nonce":     func(v url.Values) { v.Set("nonce", "replaced") },
		"challenge": func(v url.Values) { v.Set("code_challenge", pkceChallenge(sessVerifier+"x")) },
		"tenant":    func(v url.Values) { v.Set("tenant", "acme") },
		"duplicate": func(v url.Values) { v.Add("state", "second") },
		"sso step":  func(v url.Values) { v.Set("step", "sso") },
		"no step":   func(v url.Values) { v.Del("step") },
	} {
		w := approve("changed-"+strings.ReplaceAll(name, " ", "-"), origin, change)
		require.Equal(t, 400, w.Code, name)
		require.Empty(t, w.Header().Get("Location"), name)
	}
}
