// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
)

type browserStore struct {
	oneInstanceStore
	issuer  string
	revoked bool
}

func (s *browserStore) Authorized(_ context.Context, project string, actor Actor, permission string) (bool, error) {
	return !s.revoked && project == s.record.Project && actor.Issuer == s.issuer &&
		actor.Subject == "operator" && actor.Incarnation == "oidc1.console" && actor.Sid != "" &&
		(permission == PermissionRead || permission == PermissionPlan), nil
}

func TestProviderBrowser(t *testing.T) {
	const origin = "https://console.test"
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	mux := http.NewServeMux()
	idp := httptest.NewTLSServer(mux)
	defer idp.Close()
	issuer := idp.URL + "/identity"
	mux.HandleFunc("GET /identity/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]string{
			"issuer": issuer, "authorization_endpoint": issuer + "/authorize",
			"token_endpoint": issuer + "/token", "jwks_uri": issuer + "/keys",
		})
	})
	mux.HandleFunc("GET /identity/keys", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, map[string]any{"keys": []map[string]string{{
			"kty": "RSA", "e": "AQAB", "n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
		}}})
	})
	assets := fstest.MapFS{"index.html": {Data: []byte("console index")}}
	secret := make([]byte, 32)
	rand.Read(secret)
	browser, err := newBrowserLogin(issuer, origin, "console", secret, assets, idp.Client().Transport)
	require.NoError(t, err)
	store := &browserStore{oneInstanceStore: oneInstanceStore{observedInstance(time.Now())}, issuer: issuer}
	h, err := NewConsoleHandler(store, func(string) (*auth.Claims, error) {
		return nil, errSession
	}, "legacy", "v2.0.0-rc.1", time.Minute, browser)
	require.NoError(t, err)
	request := func(method, path string, cookie *http.Cookie, binding string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, origin+path, nil)
		r.Header.Set("Origin", origin)
		if cookie != nil {
			r.AddCookie(cookie)
		}
		if binding != "" {
			r.Header.Set("X-Fleet-Session", binding)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		return w
	}
	require.Equal(t, "console index", request("GET", "/projects/project-a/instances", nil, "").Body.String())
	require.Equal(t, 204, request("GET", "/auth/session", nil, "").Code)
	for _, path := range []string{"/auth/login", "/auth/logout"} {
		r := httptest.NewRequest("POST", origin+path, nil)
		r.Header.Set("Origin", "https://other.test")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		require.Equal(t, http.StatusForbidden, w.Code)
	}
	login := request("POST", "/auth/login", nil, "")
	location, err := url.Parse(login.Header().Get("Location"))
	require.NoError(t, err)
	authz := location.Query()
	mux.HandleFunc("POST /identity/token", func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("client_id") != "console" || r.FormValue("redirect_uri") != origin+"/auth/callback" ||
			r.FormValue("grant_type") != "authorization_code" || r.FormValue("code_verifier") == "" ||
			oauth2.S256ChallengeFromVerifier(r.FormValue("code_verifier")) != authz.Get("code_challenge") {
			fail(w, 400, "invalid_grant")
			return
		}
		claims := jwt.MapClaims{
			"iss": issuer, "aud": "console", "sub": "operator", "nonce": authz.Get("nonce"),
			"iat": time.Now().Unix(), "exp": time.Now().Add(time.Minute).Unix(),
		}
		switch code := r.FormValue("code"); code {
		case "good", "bad-signature":
		case "exp":
			claims["exp"] = time.Now().Add(-time.Minute).Unix()
		case "sub":
			delete(claims, "sub")
		case "multiple":
			claims["aud"] = []string{"console", "other"}
		case "iss", "aud", "nonce", "azp":
			claims[code] = "other"
		default:
			fail(w, 400, "invalid_grant")
			return
		}
		raw, err := jwt.NewWithClaims(jwt.SigningMethodRS256, claims).SignedString(key)
		if err != nil {
			t.Error(err)
		}
		if r.FormValue("code") == "bad-signature" {
			raw = raw[:strings.LastIndexByte(raw, '.')+1] + "AAAA"
		}
		writeJSON(w, 200, map[string]string{"id_token": raw, "access_token": "issuer-access", "token_type": "Bearer"})
	})
	require.Equal(t, issuer+"/authorize", strings.Split(location.String(), "?")[0])
	require.Equal(t, "code", authz.Get("response_type"))
	require.Equal(t, "openid", authz.Get("scope"))
	require.Equal(t, "S256", authz.Get("code_challenge_method"))
	require.NotEmpty(t, authz.Get("state"))
	require.NotEmpty(t, authz.Get("nonce"))
	flow := login.Result().Cookies()[0]
	require.True(t, flow.HttpOnly && flow.Secure && flow.SameSite == http.SameSiteLaxMode)
	callback := "/auth/callback?state=" + authz.Get("state") + "&code="
	for _, code := range []string{"bad-signature", "nonce", "aud", "iss", "azp", "exp", "sub", "multiple", "invalid", "good&code=x", "good&error=denied", "good&iss=x"} {
		require.Equal(t, "/?signin=failed", request("GET", callback+code, flow, "").Header().Get("Location"), code)
	}
	for _, path := range []string{"/auth/callback?state=other&code=good", callback + "good&state=other"} {
		require.Equal(t, "/?signin=failed", request("GET", path, flow, "").Header().Get("Location"))
	}
	require.Equal(t, "/?signin=failed", request("GET", callback+"good", nil, "").Header().Get("Location"))
	response := request("GET", callback+"good", flow, "")
	require.Equal(t, "/?signin=complete", response.Header().Get("Location"))
	cookies := response.Result().Cookies()
	require.Negative(t, cookies[0].MaxAge)
	session := cookies[1]
	require.True(t, session.HttpOnly && session.Secure && session.SameSite == http.SameSiteStrictMode)
	info := request("GET", "/auth/session", session, "")
	require.NotContains(t, info.Body.String(), "issuer-access")
	var result struct{ Binding string }
	require.NoError(t, json.Unmarshal(info.Body.Bytes(), &result))
	require.NotEmpty(t, result.Binding)
	otherClient := *browser
	otherClient.config.ClientID = "different"
	r := httptest.NewRequest("GET", origin+"/auth/session", nil)
	r.AddCookie(session)
	require.ErrorIs(t, otherClient.open(r, sessionCookie, &browserSession{}), errSession)
	const prefix = "/provider/v1/projects/project-a/"
	for _, path := range []string{"instances", "instances/instance-1", "instances/instance-1/capabilities", "releases/v1.18.0/profiles"} {
		get := func(project, binding string) int {
			return request("GET", strings.Replace(prefix, "project-a", project, 1)+path, session, binding).Code
		}
		require.Equal(t, 200, get("project-a", result.Binding), path)
		require.Equal(t, 401, get("project-a", ""), path)
		require.Equal(t, 401, get("project-a", "other"), path)
		require.Equal(t, 404, get("project-b", result.Binding), path)
		store.revoked = true
		require.Equal(t, 404, get("project-a", result.Binding), path)
		store.revoked = false
	}
	planBody, err := json.Marshal(planRequest{Action: "adopt", Binding: store.record.Binding})
	require.NoError(t, err)
	plan := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", origin+prefix+"instance-plans", strings.NewReader(string(planBody)))
		r.AddCookie(session)
		r.Header.Set("X-Fleet-Session", result.Binding)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	var review adoptionPlan
	require.NoError(t, json.Unmarshal(plan().Body.Bytes(), &review))
	require.Equal(t, "observeOnly", review.Mode)
	require.Equal(t, "operator", review.Actor.Subject)
	require.Equal(t, issuer, review.Actor.Issuer)
	store.record.CurrentEnrollmentUID = "replacement"
	require.Equal(t, 409, plan().Code)
	require.Equal(t, 404, request("POST", prefix+"instance-adoptions", session, result.Binding).Code)
	require.Equal(t, 501, request("POST", prefix+"instances/instance-1/operations", session, result.Binding).Code)
	require.Negative(t, request("POST", "/auth/logout", session, "").Result().Cookies()[0].MaxAge)
	session.Value = "broken" + session.Value
	require.Equal(t, 401, request("GET", "/auth/session", session, "").Code)
	w := httptest.NewRecorder()
	browser.cookie(w, sessionCookie, browserSession{Subject: "operator", ID: "sid", Binding: "expired", Expires: time.Now().Unix() - 1})
	expired := w.Result().Cookies()[0]
	require.Equal(t, 401, request("GET", prefix+"instances", expired, "expired").Code)
	require.Equal(t, 401, request("GET", "/auth/session", expired, "").Code)
}
