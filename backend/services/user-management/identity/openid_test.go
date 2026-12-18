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
	RegisterMetadataHandlers(mux, consoleIssuer)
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
			"token_endpoint_auth_methods_supported":["none","client_secret_basic","client_secret_post"],
			"code_challenge_methods_supported":["S256"],"subject_types_supported":["public"],
			"id_token_signing_alg_values_supported":["RS256"],
			"claims_supported":["iss","sub","aud","iat","exp","nonce","auth_time","amr"]
		}`, w.Body.String())
		w = httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("POST", path, nil))
		require.Equal(t, 405, w.Code)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", MetadataPathFor(consoleIssuer), nil))
	want, err := json.Marshal(BuildAuthorizationServerMetadata(consoleIssuer))
	require.NoError(t, err)
	require.Equal(t, want, w.Body.Bytes())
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
	client := validClient()
	svc := &fakeAuthorizeSvc{client: client}
	refused := func(v url.Values, reason string) {
		t.Helper()
		w := getAuthorize(svc, v)
		require.Equal(t, 302, w.Code)
		u, err := w.Result().Location()
		require.NoError(t, err)
		require.Equal(t, reason, u.Query().Get("error"))
		require.Equal(t, "the-state", u.Query().Get("state"))
	}
	refused(openIDRequest(), "invalid_scope")
	client.Scopes = append(client.Scopes, "openid")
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
	require.NotContains(t, getAuthorize(svc, v).Body.String(), "nonce")
}

func configureOpenID(t *testing.T, e *sessionEnv) *iam.OAuthClient {
	t.Helper()
	m := e.m
	m.issuerUrl, m.issuerName = consoleIssuer, consoleIssuer
	m.applyKeys(&signingKeySet{active: e.key, publicKeys: []*rsa.PublicKey{&e.key.PublicKey}})
	m.lastFollowAttempt = time.Now()
	client, err := m.ResolveAuthorizeClient(t.Context(), sessClient, sessRedirect)
	require.NoError(t, err)
	client.Scopes = []string{"openid", "read-only"}
	require.NoError(t, e.store.UpdateOAuthClient(t.Context(), client))
	return client
}

// Drive an account with no memberships through password, MFA, consent and
// code exchange against the real store and JetStream, then verify with JWKS.
func TestOpenIDConsoleSignIn(t *testing.T) {
	e := newMfaEnv(t)
	m := e.m
	configureOpenID(t, e.sessionEnv)
	_, err := e.admin.CreateIdentity(t.Context(), admin.CreateIdentityInput{Email: pwMember, Password: "pw-1", Enabled: true})
	require.NoError(t, err)
	_, recovery := e.enroll(t, pwMember, "pw-1")
	v := openIDRequest()
	const hidden = `name="nonce" value="Case-Sensitive_27.A"`
	require.Contains(t, getAuthorize(m, v).Body.String(), hidden)
	v.Set("step", "login")
	v.Set("email", pwMember)
	v.Set("password", "pw-1")
	page := postAuthorize(m, v).Body.String()
	require.Contains(t, page, hidden)
	challenge := challengeField.FindStringSubmatch(page)
	require.Len(t, challenge, 2)
	v = openIDRequest()
	v.Set("step", "mfa")
	v.Set("challenge", challenge[1])
	v.Set("code", recovery[0])
	page = postAuthorize(m, v).Body.String()
	require.Contains(t, page, hidden)
	require.NotContains(t, page, `name="tenant"`)
	identity := regexp.MustCompile(`name="identity_token" value="([^"]+)"`).FindStringSubmatch(page)
	require.Len(t, identity, 2)
	v = openIDRequest()
	v.Set("step", "consent")
	v.Set("action", "allow")
	v.Set("identity_token", identity[1])
	u, err := postAuthorize(m, v).Result().Location()
	require.NoError(t, err)
	require.Equal(t, "the-state", u.Query().Get("state"))
	require.NotEmpty(t, u.Query().Get("code"))
	require.False(t, u.Query().Has("nonce"))

	exchange := TokenHandler(m.AuthenticateClient, m.RedeemAuthorizationCode, m.RefreshOAuth, nil)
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
	require.Len(t, c, 8, "only the advertised claims")
	for _, credential := range []string{raw, access} {
		_, err = m.Validator().Validate(credential)
		require.Error(t, err)
		_, err = m.Validator().ValidateIdentity(credential)
		require.Error(t, err)
		_, err = m.Validator().ValidateRefresh(credential)
		require.Error(t, err)
	}
	info := UserinfoHandler(m.ValidateUserinfo, nil)
	require.JSONEq(t, `{"sub":"`+c["sub"].(string)+`"}`, getUserinfo(info, access).Body.String())
	for _, other := range []string{raw, identity[1], access + "broken"} {
		require.Equal(t, 401, getUserinfo(info, other).Code)
	}
	assertOAuthError(t, postForm(exchange, form), "invalid_grant")
	// A fresh code cannot be obtained by resubmitting the nonce, even
	// after redemption deleted the original code.
	u, err = postAuthorize(m, v).Result().Location()
	require.NoError(t, err)
	require.Equal(t, "invalid_request", u.Query().Get("error"))
	require.Empty(t, u.Query().Get("code"))
}

func TestOpenIDCodeBindings(t *testing.T) {
	ctx := t.Context()
	e := newSessionEnv(t)
	client := configureOpenID(t, e)
	e.createMember(t, pwMember, "pw-1")
	identity, _ := e.login(t, pwMember, "pw-1")
	subject, err := e.m.IdentitySubject(identity)
	require.NoError(t, err)
	p := ParseAuthorizeParams(openIDRequest())
	issue := func(nonce string) string {
		t.Helper()
		p.Nonce = nonce
		code, err := e.m.IssueAuthorizationCode(ctx, client, p, subject, "")
		require.NoError(t, err)
		return code
	}
	// The same registration may still ask for an ordinary tenant grant.
	legacy := e.oauthSession(t, identity)
	require.Empty(t, legacy.IDToken)
	require.NotEmpty(t, legacy.RefreshToken)
	require.Equal(t, 200, getUserinfo(UserinfoHandler(e.m.ValidateUserinfo, nil), legacy.AccessToken).Code)

	_, err = e.m.RedeemAuthorizationCode(ctx, issue("pkce"), sessClient, sessRedirect, "wrong", nil)
	assertOAuthErrorCode(t, err, "invalid_grant")
	_, err = e.m.RedeemAuthorizationCode(ctx, issue("client"), "other", sessRedirect, sessVerifier, nil)
	assertOAuthErrorCode(t, err, "invalid_grant")
	_, err = e.m.RedeemAuthorizationCode(ctx, issue("redirect"), sessClient, "https://other.example", sessVerifier, nil)
	assertOAuthErrorCode(t, err, "invalid_grant")
	_, err = e.m.RedeemAuthorizationCode(ctx, issue("resource"), sessClient, sessRedirect, sessVerifier, []string{"https://mcp.example.com"})
	assertOAuthErrorCode(t, err, "invalid_target")

	code := issue("missing")
	entry, err := e.m.codesKV.Get(code)
	require.NoError(t, err)
	var rec AuthorizationCode
	require.NoError(t, json.Unmarshal(entry.Value(), &rec))
	require.Equal(t, "oidc", rec.Kind)
	rec.Nonce = ""
	require.NoError(t, e.m.SaveAuthorizationCode("missing-nonce", rec))
	_, err = e.redeem("missing-nonce")
	assertOAuthErrorCode(t, err, "invalid_grant")

	code = issue("revoked-client")
	client.Scopes = []string{"read-only"}
	require.NoError(t, e.store.UpdateOAuthClient(ctx, client))
	_, err = e.redeem(code)
	assertOAuthErrorCode(t, err, "invalid_grant")
	client.Scopes = []string{"openid"}
	require.NoError(t, e.store.UpdateOAuthClient(ctx, client))

	store := e.m.refreshKV
	e.m.refreshKV = &hookKV{KeyValue: store, failCreate: errors.New("unavailable")}
	p.Nonce = "unavailable"
	got, err := e.m.IssueAuthorizationCode(ctx, client, p, subject, "")
	require.Error(t, err)
	require.Empty(t, got)
	e.m.refreshKV = store

	code = issue("signer")
	e.m.activeKey = nil
	_, err = e.redeem(code)
	assertOAuthErrorCode(t, err, "server_error")
	e.m.activeKey = e.key

	sub := func(nonce string) string {
		t.Helper()
		tokens, err := e.redeem(issue(nonce))
		require.NoError(t, err)
		claims, err := e.m.ValidateUserinfo(tokens.AccessToken)
		require.NoError(t, err)
		return claims.Subject
	}
	before := sub("first")
	code = issue("revoked-session")
	_, err = e.admin.SetPassword(ctx, pwMember, "pw-2")
	require.NoError(t, err)
	_, err = e.redeem(code)
	assertOAuthErrorCode(t, err, "invalid_grant")
	p.Nonce = "ended"
	_, err = e.m.IssueAuthorizationCode(ctx, client, p, subject, "")
	require.ErrorIs(t, err, ErrInvalidToken)
	identity, _ = e.login(t, pwMember, "pw-2")
	subject, err = e.m.IdentitySubject(identity)
	require.NoError(t, err)
	// Vary the nonce length for the same account, then match the original
	// length for its replacement. Only the account should affect sub.
	require.Equal(t, before, sub("after-password-reset"))
	_, err = e.admin.DeleteIdentity(ctx, pwMember)
	require.NoError(t, err)
	e.createMember(t, pwMember, "pw-3")
	identity, _ = e.login(t, pwMember, "pw-3")
	subject, err = e.m.IdentitySubject(identity)
	require.NoError(t, err)
	require.NotEqual(t, before, sub("again"))
}

func TestOpenIDRefusesTenantCredentials(t *testing.T) {
	ctx := t.Context()
	e := newSessionEnv(t)
	client := configureOpenID(t, e)
	p := ParseAuthorizeParams(openIDRequest())
	for _, method := range []string{SessionMethodSso, SessionMethodPassword} {
		id := &iam.Identity{Email: method + "@example.com", Enabled: true, PasswordFromInvitation: method == SessionMethodPassword}
		require.NoError(t, e.store.CreateIdentity(ctx, id))
		sid, err := e.m.putSession(sessionRecord{
			Email: id.Email, Epoch: id.SessionEpoch, Method: method, Anchor: time.Now(), Amr: auth.AmrPasswordOnly(),
		})
		require.NoError(t, err)
		subject := IdentitySubject{Email: id.Email, SessionID: sid, SessionEpoch: auth.SessionEpoch(id.SessionEpoch)}
		_, err = e.m.IssueAuthorizationCode(ctx, client, p, subject, "")
		require.ErrorIs(t, err, ErrInvalidToken)
	}
}
