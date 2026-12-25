// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package provider

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/devicechain-io/dc-fleet/commitpoint"
	fixture "github.com/devicechain-io/dc-fleet/internal/provideridentitytest"
	"github.com/devicechain-io/dc-fleet/schema"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/glebarez/sqlite"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
	"gorm.io/gorm"
)

const (
	consoleOrigin = "https://console.test"
	projectPath   = "/provider/v1/projects/project-a/"
)

type fakeStanding struct {
	last    commitpoint.Session
	calls   int
	refusal string
}

func (f *fakeStanding) SessionStanding(_ context.Context, sessions []commitpoint.Session) ([]commitpoint.SessionStanding, error) {
	f.last = sessions[0]
	f.calls++
	answer := commitpoint.SessionStanding{Session: f.last, Standing: true}
	switch f.refusal {
	case "unavailable":
		return []commitpoint.SessionStanding{answer}, errors.New("standing offline")
	case "revoked":
		answer.Standing = false
	case "wrong":
		answer.Session.Sid = "different"
	case "duplicate":
		return []commitpoint.SessionStanding{answer, answer}, nil
	case "missing":
		return nil, nil
	}
	return []commitpoint.SessionStanding{answer}, nil
}

type issuedCode struct {
	authz url.Values
	token string
}

type testIssuer struct {
	BrowserIssuer
	key   *rsa.PrivateKey
	mu    sync.Mutex
	codes map[string]issuedCode
	calls int
}

func newTestIssuer(t *testing.T, issuer string, keys map[string]*rsa.PublicKey) *testIssuer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	idp := &testIssuer{key: key, codes: make(map[string]issuedCode)}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		idp.mu.Lock()
		defer idp.mu.Unlock()
		idp.calls++
		code := r.FormValue("code")
		issued, ok := idp.codes[code]
		delete(idp.codes, code)
		if !ok || r.Method != "POST" || r.URL.Path != "/token" || r.FormValue("client_id") != fixture.ClientID ||
			r.FormValue("redirect_uri") != issued.authz.Get("redirect_uri") || r.FormValue("grant_type") != "authorization_code" ||
			oauth2.S256ChallengeFromVerifier(r.FormValue("code_verifier")) != issued.authz.Get("code_challenge") {
			fail(w, 400, "invalid_grant")
			return
		}
		writeJSON(w, 200, map[string]string{"id_token": issued.token, "access_token": "issuer-access", "token_type": "Bearer"})
	}))
	t.Cleanup(server.Close)
	public := []crypto.PublicKey{&key.PublicKey}
	for _, k := range keys {
		public = append(public, k)
	}
	// Exercise real RS256 verification. Leave claim checks to the handler so
	// that a missing check there cannot be masked by the test verifier.
	idp.BrowserIssuer = BrowserIssuer{
		Issuer: issuer, ClientID: fixture.ClientID, AuthURL: server.URL + "/authorize", TokenURL: server.URL + "/token",
		Transport: server.Client().Transport,
		Verifier: oidc.NewVerifier(issuer, &oidc.StaticKeySet{PublicKeys: public}, &oidc.Config{
			SkipIssuerCheck: true, SkipClientIDCheck: true, SkipExpiryCheck: true,
		}),
	}
	return idp
}

func (i *testIssuer) exchanges() int {
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.calls
}

type consoleTest struct {
	t *testing.T
	http.Handler
	key      []byte
	browser  *BrowserLogin
	store    *contractGrantStore
	standing *fakeStanding
	builtin  *testIssuer
	external *testIssuer
}

func newConsoleTest(t *testing.T, f fixture.Fixtures, dual bool) *consoleTest {
	t.Helper()
	c := &consoleTest{t: t, standing: &fakeStanding{}, builtin: newTestIssuer(t, fixture.BuiltinIssuer, f.BuiltinKeys)}
	var external *BrowserIssuer
	if dual {
		c.external = newTestIssuer(t, fixture.ExternalIssuer, f.ExternalKeys)
		external = &c.external.BrowserIssuer
	}
	assets := fstest.MapFS{"index.html": {Data: []byte("console index")}}
	secret := make([]byte, 32)
	rand.Read(secret)
	c.key = secret
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { pool.Close() })
	for _, m := range schema.Migrations {
		if m.ID == "20270407000001" {
			require.NoError(t, m.Migrate(db))
			require.NoError(t, m.Migrate(db))
		}
	}
	c.browser, err = NewBrowserLogin(consoleOrigin, secret, assets, c.builtin.BrowserIssuer, external, c.standing, db, nil)
	require.NoError(t, err)
	c.store = &contractGrantStore{oneInstanceStore: oneInstanceStore{observedInstance(time.Now())}, grantee: Actor{
		Issuer: fixture.BuiltinIssuer, Subject: fixture.Principal, Incarnation: auth.IdentityIncarnation(fixture.Epoch),
	}}
	f.BuiltinKeys[auth.Thumbprint(&c.builtin.key.PublicKey)] = &c.builtin.key.PublicKey
	c.Handler, err = NewConsoleHandler(c.store, auth.NewValidatorFromKeys(f.BuiltinKeys).ValidateIdentity,
		fixture.BuiltinIssuer, "v1.17.0", time.Minute, c.browser)
	require.NoError(t, err)
	return c
}

func (c *consoleTest) request(method, path string, cookie *http.Cookie, binding string, edits ...func(*http.Request)) *httptest.ResponseRecorder {
	c.t.Helper()
	r := httptest.NewRequest(method, consoleOrigin+path, nil)
	r.Header.Set("Origin", consoleOrigin)
	if cookie != nil {
		r.AddCookie(cookie)
	}
	if binding != "" {
		r.Header.Set("X-Fleet-Session", binding)
	}
	for _, edit := range edits {
		edit(r)
	}
	w := httptest.NewRecorder()
	c.ServeHTTP(w, r)
	require.Equal(c.t, "no-store", w.Header().Get("Cache-Control"))
	return w
}

type transaction struct {
	*consoleTest
	idp      *testIssuer
	authz    url.Values
	cookie   *http.Cookie
	callback string
	claims   jwt.MapClaims
}

func (c *consoleTest) start(mode string) *transaction {
	return c.startAt(mode, "/")
}

func (c *consoleTest) startAt(mode, target string) *transaction {
	t := c.t
	t.Helper()
	idp := c.builtin
	if mode == "external" {
		idp = c.external
	}
	login := c.request("POST", "/auth/login/"+mode+"?returnTo="+url.QueryEscape(target), nil, "")
	location, err := url.Parse(login.Header().Get("Location"))
	require.NoError(t, err)
	authz := location.Query()
	require.Equal(t, idp.AuthURL, strings.Split(location.String(), "?")[0])
	require.Equal(t, consoleOrigin+"/auth/callback/"+mode, authz.Get("redirect_uri"))
	require.Equal(t, fixture.ClientID, authz.Get("client_id"))
	require.Equal(t, "code", authz.Get("response_type"))
	require.Equal(t, "openid", authz.Get("scope"))
	require.Equal(t, "S256", authz.Get("code_challenge_method"))
	require.NotEmpty(t, authz.Get("state"))
	require.NotEmpty(t, authz.Get("nonce"))
	flow := login.Result().Cookies()[0]
	require.True(t, flow.HttpOnly && flow.Secure && flow.SameSite == http.SameSiteLaxMode)
	callback := "/auth/callback/" + mode + "?state=" + authz.Get("state") + "&code="
	now := time.Now()
	claims := jwt.MapClaims{
		"iss": idp.Issuer, "aud": fixture.ClientID, "sub": fixture.BuiltinSub, "nonce": authz.Get("nonce"),
		"iat": now.Unix(), "exp": now.Add(time.Hour).Unix(), "auth_time": now.Add(-time.Minute).Unix(),
		"mfa_time": now.Unix(), "amr": auth.AmrPasswordOTP(), "sid": fixture.SID,
		"dc_principal": fixture.Principal, "sep": fixture.Epoch,
	}
	if mode == "external" {
		claims["sub"], claims["email"] = fixture.ExternalSub, fixture.Principal
	}
	return &transaction{c, idp, authz, flow, callback, claims}
}

func (x *transaction) alter(edit func(*loginFlow)) {
	r := httptest.NewRequest("GET", "/", nil)
	r.AddCookie(x.cookie)
	var f loginFlow
	require.NoError(x.t, x.browser.open(r, flowCookie, &f))
	edit(&f)
	w := httptest.NewRecorder()
	x.browser.cookie(w, flowCookie, f)
	x.cookie = w.Result().Cookies()[0]
}

func (x *transaction) issue(raw string) string {
	if raw == "" {
		var err error
		raw, err = jwt.NewWithClaims(jwt.SigningMethodRS256, x.claims).SignedString(x.idp.key)
		require.NoError(x.t, err)
	}
	code := rand.Text()
	x.idp.mu.Lock()
	x.idp.codes[code] = issuedCode{x.authz, raw}
	x.idp.mu.Unlock()
	return x.callback + code
}

func (x *transaction) refuse(path string) {
	x.t.Helper()
	w := x.request("GET", path, x.cookie, "")
	require.Equal(x.t, http.StatusSeeOther, w.Code)
	require.Equal(x.t, "/?signin=failed", w.Header().Get("Location"))
	require.Empty(x.t, w.Result().Cookies())
}

func (x *transaction) complete(raw string) (*http.Cookie, string) {
	t := x.t
	t.Helper()
	w := x.request("GET", x.issue(raw), x.cookie, "")
	require.Equal(t, "/?signin=complete", w.Header().Get("Location"))
	cookies := w.Result().Cookies()
	require.Len(t, cookies, 1)
	session := cookies[0]
	require.True(t, session.HttpOnly && session.Secure && session.SameSite == http.SameSiteStrictMode)
	info := x.request("GET", "/auth/session", session, "")
	require.Equal(t, 200, info.Code)
	require.NotContains(t, info.Body.String(), "issuer-access")
	require.NotContains(t, info.Body.String(), string(fixture.SID))
	var result struct {
		Binding string
		Expires int64
	}
	require.NoError(t, json.Unmarshal(info.Body.Bytes(), &result))
	require.NotEmpty(t, result.Binding)
	require.NotEqual(t, string(fixture.SID), result.Binding)
	maxLife := 5 * time.Minute
	if x.idp == x.external {
		maxLife = 15 * time.Minute
	}
	require.LessOrEqual(t, result.Expires, time.Now().Add(maxLife).Unix())
	require.LessOrEqual(t, result.Expires, x.claims["exp"].(int64))
	return session, result.Binding
}

func TestBrowserTransaction(t *testing.T) {
	c := newConsoleTest(t, fixture.New(t), true)
	for _, tc := range []struct {
		name string
		edit func(*loginFlow)
	}{
		{"mode", func(f *loginFlow) { f.Mode = IdentityIssuerExternal }},
		{"registration", func(f *loginFlow) { f.Pin = "different" }},
		{"return", func(f *loginFlow) { f.ReturnTo = "//elsewhere.example" }},
		{"verifier", func(f *loginFlow) { f.Verifier = oauth2.GenerateVerifier() }},
		{"expired", func(f *loginFlow) { f.Expires = time.Now().Unix() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c.t = t
			x := c.start("builtin")
			x.alter(tc.edit)
			x.refuse(x.issue(""))
		})
	}
	c.t = t
	x := c.start("builtin")
	path := x.issue("")
	x.refuse(strings.Replace(path, "builtin", "external", 1))
	x.refuse(strings.Replace(path, x.authz.Get("state"), "wrong", 1))
	for _, suffix := range []string{"&code=x", "&error=denied", "&state=other", "&iss=x"} {
		x.refuse(path + suffix)
	}
	x.cookie.Value = "broken" + x.cookie.Value
	x.refuse(path)
	x.cookie = nil
	x.refuse(path)
	require.Equal(t, 1, c.builtin.exchanges()+c.external.exchanges()) // wrong verifier refused at exchange
	x = c.start("external")
	x.refuse(strings.Replace(x.issue(""), "external", "builtin", 1))
	require.Equal(t, 1, c.builtin.exchanges())
	x.claims["exp"] = time.Now().Unix() + 60
	x.complete("")
	x.refuse(x.issue("")) // a fresh code under the same sealed flow
	require.Equal(t, 2, c.external.exchanges())
	c.start("external").complete("")
	x = c.start("builtin")
	x.refuse(x.callback + "spent")
	x.complete("") // failed exchange did not consume the flow
	x = c.start("builtin")
	path = x.issue("")
	require.Equal(t, "/?signin=complete", x.request("GET", path, x.cookie, "").Header().Get("Location"))
	// A spent code is rejected even when presented with another fresh flow.
	other := c.start("builtin")
	other.refuse(other.callback + strings.TrimPrefix(path, x.callback))
}

func TestBrowserClaims(t *testing.T) {
	f := fixture.New(t)
	c := newConsoleTest(t, f, true)
	for _, key := range []string{"iat", "exp", "auth_time", "mfa_time", "sid", "sep", "dc_principal", "sub", "amr", "nonce"} {
		x := c.start("builtin")
		delete(x.claims, key)
		x.refuse(x.issue(""))
	}
	for key, value := range (jwt.MapClaims{
		"iss": fixture.ManagedIssuer, "nonce": "wrong", "aud": "other", "azp": "wrong", "amr": auth.AmrPasswordOnly(),
		"exp": time.Now().Unix() - 1, "mfa_time": time.Now().Unix() + 300,
	}) {
		x := c.start("builtin")
		x.claims[key] = value
		x.refuse(x.issue(""))
	}
	// No UM standing check on this path can mask an expired ID token.
	x := c.start("external")
	x.claims["exp"] = time.Now().Unix() - 1
	x.refuse(x.issue(""))
	x = c.start("builtin")
	x.claims["aud"] = []string{fixture.ClientID, "other"}
	x.refuse(x.issue(""))
	for _, bad := range []string{f.ManagedIDToken, f.WrongKeyIDToken, f.ExternalIDToken, f.BuiltinBearer} {
		x = c.start("builtin")
		x.alter(func(f *loginFlow) { f.Nonce = fixture.Nonce })
		x.refuse(x.issue(bad))
	}
	x = c.start("builtin")
	x.claims["amr"] = auth.AmrPasswordRecovery()
	x.claims["exp"] = time.Now().Unix() + 50
	recovery, _ := x.complete("")
	// A recovery code signs in, and is no evidence for an approval.
	code, _ := c.start("builtin").complete("")
	for cookie, proves := range map[*http.Cookie]bool{recovery: false, code: true} {
		r := httptest.NewRequest("GET", "/", nil)
		r.AddCookie(cookie)
		var s browserSession
		require.NoError(t, c.browser.open(r, sessionCookie, &s))
		require.Equal(t, proves, s.StepUp != 0)
	}
}

// Only a built-in console session, which is asked about on every request, manages an instance or
// changes one. A bearer token and an external sign-in hold the same grants here and are refused.
func TestChangesNeedTheConsoleSignIn(t *testing.T) {
	f := fixture.New(t)
	c := newConsoleTest(t, f, true)
	c.store.all = true
	const instance = projectPath + "instances/instance-1/"
	routes := []string{"management", "operations", "operations/op/approvals", "operations/op/cancel", "operations/op/close"}
	const refused = `{"code":"BuiltinSignInRequired"}` + "\n"
	session, binding := c.start("builtin").complete("")
	for _, route := range routes {
		w := c.request("POST", instance+route, nil, "", func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+f.BuiltinBearer) })
		require.Equal(t, 403, w.Code, route)
		require.Equal(t, refused, w.Body.String(), route)
		w = c.request("POST", instance+route, session, binding)
		require.NotEqual(t, 403, w.Code, route)
		require.NotEqual(t, 404, w.Code, route)
	}
	c.store.grantee = Actor{Issuer: fixture.ExternalIssuer, Subject: fixture.ExternalSub,
		Incarnation: ExternalIdentityIncarnationPrefix + fixture.ClientID}
	session, binding = c.start("external").complete("")
	for _, route := range routes {
		w := c.request("POST", instance+route, session, binding)
		require.Equal(t, 403, w.Code, route)
		require.Equal(t, refused, w.Body.String(), route)
	}
}

func TestBrowserGrants(t *testing.T) {
	f := fixture.New(t)
	c := newConsoleTest(t, f, true)
	withBearer := func(token string) func(*http.Request) {
		return func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) }
	}
	const list = projectPath + "instances"
	require.Equal(t, 200, c.request("GET", list, nil, "", withBearer(f.BuiltinBearer)).Code)
	issuer := auth.NewIssuer(c.builtin.key, fixture.BuiltinIssuer, time.Minute, time.Hour)
	access, err := issuer.IssueOAuthAccess("tenant", fixture.Principal, nil, nil, "read", nil, false, fixture.ClientID, "test")
	require.NoError(t, err)
	for _, bad := range []string{f.BuiltinIDToken, f.ManagedBearer, f.WrongKeyBearer, f.ExternalIDToken, access.Token} {
		require.Equal(t, 401, c.request("GET", list, nil, "", withBearer(bad)).Code)
	}
	for _, test := range []struct {
		mode, token string
		status      int
	}{
		{"builtin", f.BuiltinIDToken, 200},
		{"builtin", f.RecreatedIDToken, 404},
		{"external", f.ExternalIDToken, 404},
	} {
		x := c.start(test.mode)
		x.alter(func(f *loginFlow) { f.Nonce = fixture.Nonce })
		calls := c.standing.calls
		session, binding := x.complete(test.token)
		require.Equal(t, test.status, c.request("GET", list, session, binding).Code)
		if test.mode == "external" {
			c.store.grantee = Actor{Issuer: fixture.ExternalIssuer, Subject: fixture.Principal, Incarnation: "oidc1.fleet-console"}
			require.Equal(t, 404, c.request("GET", list, session, binding).Code)
			c.store.grantee.Subject = fixture.ExternalSub
			require.Equal(t, 200, c.request("GET", list, session, binding).Code)
			require.Equal(t, calls, c.standing.calls)
		}
	}
}

func TestBrowserStanding(t *testing.T) {
	c := newConsoleTest(t, fixture.New(t), false)
	info := c.request("GET", "/auth/session", nil, "")
	require.Equal(t, 204, info.Code)
	require.Equal(t, "false", info.Header().Get("X-Fleet-External"))
	require.Equal(t, 404, c.request("POST", "/auth/login/external", nil, "").Code)
	x := c.start("builtin")
	session, binding := x.complete("")
	require.Equal(t, commitpoint.Session{
		Issuer: fixture.BuiltinIssuer, Subject: fixture.Principal,
		Incarnation: auth.IdentityIncarnation(fixture.Epoch), Sid: string(fixture.SID),
	}, c.standing.last)
	require.Equal(t, 200, c.request("GET", projectPath+"instances", session, binding).Code)
	for _, reason := range []string{"unavailable", "wrong", "duplicate", "missing", "revoked"} {
		c.standing.refusal = reason
		x = c.start("builtin")
		x.refuse(x.issue(""))
		for _, path := range []string{"/auth/session", projectPath + "instances", projectPath + "instance-plans", projectPath + "instance-adoptions"} {
			method := "GET"
			if strings.Contains(path, "instance-") {
				method = "POST"
			}
			c.store.asked = false
			w := c.request(method, path, session, binding)
			require.False(t, c.store.asked)
			if reason == "revoked" {
				require.Equal(t, 401, w.Code)
				require.Negative(t, w.Result().Cookies()[0].MaxAge)
			} else {
				require.Equal(t, 503, w.Code, reason+" "+path)
				require.Empty(t, w.Result().Cookies())
				c.standing.refusal = ""
				require.Equal(t, 200, c.request("GET", "/auth/session", session, "").Code)
				c.standing.refusal = reason
			}
		}
	}
	// Once standing recovers, a replica must still reject the copied cookie.
	c.standing.refusal = ""
	require.Equal(t, 401, c.replica(c.key, nil).request("GET", "/auth/session", session, "").Code)
}

func TestProviderBrowser(t *testing.T) {
	f := fixture.New(t)
	c := newConsoleTest(t, f, true)
	require.Equal(t, "console index", c.request("GET", "/projects/project-a/instances", nil, "").Body.String())
	require.Equal(t, "true", c.request("GET", "/auth/session", nil, "").Header().Get("X-Fleet-External"))
	foreign := func(r *http.Request) { r.Header.Set("Origin", "https://other.test") }
	for _, path := range []string{"/auth/login/builtin", "/auth/login/external", "/auth/logout"} {
		require.Equal(t, 403, c.request("POST", path, nil, "", foreign).Code)
	}
	session, binding := c.start("builtin").complete("")
	for _, path := range []string{"instances", "instances/instance-1", "instances/instance-1/capabilities", "releases/v1.17.0/profiles"} {
		w := c.request("GET", projectPath+path, session, binding)
		require.Equal(t, 200, w.Code, path)
		if strings.HasSuffix(path, "capabilities") {
			require.Contains(t, w.Body.String(), `"executableActions":[]`)
		}
		require.Equal(t, 401, c.request("GET", projectPath+path, session, "").Code)
		require.Equal(t, 401, c.request("GET", projectPath+path, session, "other").Code)
		require.Equal(t, 404, c.request("GET", "/provider/v1/projects/project-b/"+path, session, binding).Code)
	}
	const list = projectPath + "instances"
	bearer := func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+f.BuiltinBearer) }
	require.Equal(t, 401, c.request("GET", list, session, "", bearer).Code)
	require.Equal(t, 401, c.request("GET", list, session, binding, bearer).Code)
	require.Equal(t, 401, c.request("GET", list, nil, binding, bearer).Code)
	require.Equal(t, 401, c.request("GET", list, session, binding, func(r *http.Request) {
		r.Header.Add("X-Fleet-Session", binding)
	}).Code)
	require.Equal(t, 401, c.request("GET", list, session, binding, func(r *http.Request) { r.AddCookie(session) }).Code)
	require.Equal(t, 401, c.request("POST", projectPath+"instance-adoptions", session, binding, foreign).Code)
	c.store.err = errors.New("unavailable")
	require.Equal(t, 503, c.request("GET", list, session, binding).Code)
	c.store.err = nil
	planBody, err := json.Marshal(planRequest{Action: "adopt", Binding: c.store.record.Binding})
	require.NoError(t, err)
	plan := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", consoleOrigin+projectPath+"instance-plans", strings.NewReader(string(planBody)))
		r.AddCookie(session)
		r.Header.Set("Origin", consoleOrigin)
		r.Header.Set("X-Fleet-Session", binding)
		w := httptest.NewRecorder()
		c.ServeHTTP(w, r)
		return w
	}
	var review adoptionPlan
	require.NoError(t, json.Unmarshal(plan().Body.Bytes(), &review))
	require.Equal(t, "observeOnly", review.Mode)
	require.Equal(t, fixture.Principal, review.Actor.Subject)
	require.Equal(t, fixture.BuiltinIssuer, review.Actor.Issuer)
	c.store.record.CurrentEnrollmentUID = "replacement"
	require.Equal(t, 409, plan().Code)
	require.Equal(t, 404, c.request("POST", projectPath+"instance-adoptions", session, binding).Code)
	require.Equal(t, 501, c.request("POST", list, session, binding).Code)
	require.Equal(t, 404, c.request("POST", list+"/instance-1/operations", session, binding).Code, "planning does not allow a change")

	r := httptest.NewRequest("GET", "/", nil)
	r.AddCookie(session)
	var s browserSession
	require.NoError(t, c.browser.open(r, sessionCookie, &s))
	for _, change := range []func(*browserSession){
		func(s *browserSession) { s.Pin = "other" },
		func(s *browserSession) { s.Mode = IdentityIssuerExternal },
		func(s *browserSession) { s.FlowID = rand.Text() },
	} {
		stale := s
		change(&stale)
		w := httptest.NewRecorder()
		c.browser.cookie(w, sessionCookie, stale)
		require.Equal(t, 401, c.request("GET", list, w.Result().Cookies()[0], binding).Code)
	}
	s.Expires = time.Now().Unix()
	w := httptest.NewRecorder()
	c.browser.cookie(w, sessionCookie, s)
	expired := w.Result().Cookies()[0]
	require.Equal(t, 401, c.request("GET", list, expired, binding).Code)
	require.Equal(t, 401, c.request("GET", "/auth/session", expired, "").Code)
	s.registration = c.browser.issuers[IdentityIssuerExternal].registration(IdentityIssuerExternal)
	w = httptest.NewRecorder()
	c.browser.cookie(w, sessionCookie, s)
	require.Equal(t, 401, c.request("GET", "/auth/session", w.Result().Cookies()[0], "").Code)
	session.Value = "broken" + session.Value
	require.Equal(t, 401, c.request("GET", "/auth/session", session, "").Code)
}

func (c *consoleTest) replica(current, previous []byte) *consoleTest {
	t := c.t
	other := *c
	var external *BrowserIssuer
	if c.external != nil {
		external = &c.external.BrowserIssuer
	}
	b, err := NewBrowserLogin(consoleOrigin, current, c.browser.assets, c.builtin.BrowserIssuer, external, c.standing, c.browser.db, previous)
	require.NoError(t, err)
	other.browser = b
	other.Handler, err = NewConsoleHandler(c.store, func(string) (*auth.Claims, error) { return nil, errSession }, fixture.BuiltinIssuer, "v1.17.0", time.Minute, b)
	require.NoError(t, err)
	return &other
}

func TestReplicaLoginLogout(t *testing.T) {
	a := newConsoleTest(t, fixture.New(t), true)
	b := a.replica(a.key, nil)
	x := a.start("builtin")
	x.consoleTest = b
	cookie, binding := x.complete("")
	x.consoleTest = a
	x.refuse(x.issue(""))
	require.Equal(t, 2, a.builtin.exchanges())
	require.Equal(t, 200, a.request("GET", projectPath+"instances", cookie, binding).Code)
	late := a.request("GET", x.issue(""), x.cookie, "", func(r *http.Request) { r.AddCookie(cookie) })
	require.Empty(t, late.Result().Cookies())
	require.Equal(t, 200, b.request("GET", "/auth/session", cookie, "").Code)
	require.Equal(t, 303, a.request("POST", "/auth/logout", cookie, "").Code)
	require.Equal(t, 401, b.request("GET", "/auth/session", cookie, "").Code)
	require.Equal(t, 401, b.request("GET", projectPath+"instances", cookie, binding).Code)
}

func TestOverlappingSealingKeys(t *testing.T) {
	a := newConsoleTest(t, fixture.New(t), true)
	next := make([]byte, 32)
	rand.Read(next)
	staged := a.replica(a.key, next)
	rotated := a.replica(next, a.key)
	old, _ := a.start("external").complete("")
	require.Equal(t, 200, rotated.request("GET", "/auth/session", old, "").Code)
	x := staged.start("builtin")
	x.consoleTest = rotated
	fresh, _ := x.complete("")
	require.Equal(t, 200, staged.request("GET", "/auth/session", fresh, "").Code)
	require.Equal(t, 401, a.request("GET", "/auth/session", fresh, "").Code)
	retired := a.replica(next, nil)
	require.Equal(t, 401, retired.request("GET", "/auth/session", old, "").Code)
	require.Equal(t, 200, retired.request("GET", "/auth/session", fresh, "").Code)
}

type standingHook func()

func (h standingHook) SessionStanding(ctx context.Context, s []commitpoint.Session) ([]commitpoint.SessionStanding, error) {
	h()
	return []commitpoint.SessionStanding{{Session: s[0], Standing: true}}, nil
}

func TestLogoutDuringCallback(t *testing.T) {
	a := newConsoleTest(t, fixture.New(t), false)
	b := a.replica(a.key, nil)
	current, _ := a.start("builtin").complete("")
	x := a.start("builtin")
	a.browser.standing = standingHook(func() {
		require.Equal(t, 303, b.request("POST", "/auth/logout", current, "", func(r *http.Request) { r.AddCookie(x.cookie) }).Code)
	})
	x.refuse(x.issue(""))
	var live int64
	require.NoError(t, a.browser.db.Table(browserTable).Where("subject IS NOT NULL AND ended_at IS NULL").Count(&live).Error)
	require.Zero(t, live)
}

func TestReplicaFlowUsedOnce(t *testing.T) {
	a := newConsoleTest(t, fixture.New(t), false)
	b := a.replica(a.key, nil)
	x := a.start("builtin")
	path := x.issue("")
	result := a.request("GET", path, x.cookie, "")
	require.Equal(t, "/?signin=complete", result.Header().Get("Location"))
	cookie := result.Result().Cookies()[0]
	// The callback committed first. A logout carrying only the old flow
	// cannot cancel the session that already won.
	require.Equal(t, 303, b.request("POST", "/auth/logout", x.cookie, "").Code)
	require.Equal(t, 200, b.request("GET", "/auth/session", cookie, "").Code)
	for _, replica := range []*consoleTest{a, b} {
		x.consoleTest = replica
		x.refuse(path)
		x.refuse(x.issue(""))
	}
	require.Equal(t, 303, b.request("POST", "/auth/logout", cookie, "").Code)
	x.refuse(x.issue(""))
}

func TestBrowserCookieBounds(t *testing.T) {
	c := newConsoleTest(t, fixture.New(t), true)
	c.external.Issuer += "/" + strings.Repeat("a", 8192)
	c = c.replica(c.key, nil)
	target := "/projects/" + strings.Repeat("a", maxReturnPath-len("/projects/"))
	x := c.startAt("external", target)
	require.Less(t, len(x.cookie.String()), 4096)
	w := x.request("GET", x.issue(""), x.cookie, "")
	require.Equal(t, target+"?signin=complete", w.Header().Get("Location"))
	require.Less(t, len(w.Header().Get("Set-Cookie")), 4096)
	for _, path := range []string{target + "a", "https://other.example", "//other.example", "/\\other", "/%2fother", "/../other", "/\n/other", "relative"} {
		require.Equal(t, 400, c.request("POST", "/auth/login/builtin?returnTo="+url.QueryEscape(path), nil, "").Code, path)
	}
}

func TestExternalIssuerError(t *testing.T) {
	c := newConsoleTest(t, fixture.New(t), true)
	x := c.start("external")
	path := strings.TrimSuffix(x.callback, "code=") + "error=unauthorized_client&error_description=private"
	require.Equal(t, "/?signin=failed&issuerError=unauthorized_client", x.request("GET", path, x.cookie, "").Header().Get("Location"))
	x.refuse(strings.Replace(path, x.authz.Get("state"), "wrong", 1))
	x.refuse(strings.Replace(path, "unauthorized_client", "private", 1))
}

func TestLoginFloodDoesNotBlockAnotherClient(t *testing.T) {
	c := newConsoleTest(t, fixture.New(t), false)
	for range 4096 {
		require.Equal(t, http.StatusSeeOther, c.request("POST", "/auth/login/builtin", nil, "").Code)
	}
	other := c.replica(c.key, nil)
	require.Equal(t, http.StatusSeeOther, other.request("POST", "/auth/login/builtin", nil, "").Code)
	var count int64
	require.NoError(t, c.browser.db.Table(browserTable).Count(&count).Error)
	require.Zero(t, count, "unauthenticated login wrote to the database")
	other.start("builtin").complete("")
}

func TestBrowserExpiryCleanup(t *testing.T) {
	c := newConsoleTest(t, fixture.New(t), false)
	db := c.browser.db
	require.Error(t, db.Exec("INSERT INTO provider_browser_states (flow_id,issuer_kind,expires_at,retain_till,tenant_id) VALUES ('x','builtin',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP,'tenant')").Error)
	x := c.start("builtin")
	cookie, _ := x.complete("")
	var row providerBrowserState
	require.NoError(t, db.First(&row).Error)
	require.True(t, row.RetainTill.After(row.ExpiresAt))
	past := time.Now().Add(-time.Hour)
	require.NoError(t, db.Model(&row).Update("expires_at", past).Error)
	require.Equal(t, 401, c.request("GET", "/auth/session", cookie, "").Code)
	require.NoError(t, db.Create(&providerBrowserState{FlowID: "old", ExpiresAt: past, RetainTill: past}).Error)
	c.start("builtin").complete("")
	x.refuse(x.issue(""))
	var count int64
	require.NoError(t, db.Table(browserTable).Count(&count).Error)
	require.EqualValues(t, 2, count)
}

func TestCanonicalConsoleOrigin(t *testing.T) {
	c := newConsoleTest(t, fixture.New(t), false)
	for _, origin := range []string{consoleOrigin + ":443", consoleOrigin + ":0443", consoleOrigin + ":65536", "https://Console.test"} {
		_, err := NewBrowserLogin(origin, c.key, c.browser.assets, c.builtin.BrowserIssuer, nil, c.standing, c.browser.db, nil)
		require.Error(t, err, origin)
	}
}

func TestAPIOnlyContract(t *testing.T) {
	h, err := NewReleaseHandler(oneInstanceStore{observedInstance(time.Now())}, func(string) (*auth.Claims, error) { return identityClaims("iss", "user", "epoch"), nil }, "iss", "v2.0.0-rc.1", time.Minute)
	require.NoError(t, err)
	for _, path := range []string{"/", "/auth/session", "/auth/callback/builtin", "/auth/login/builtin", "/auth/logout"} {
		for _, method := range []string{"GET", "POST"} {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(method, path, nil))
			require.Equal(t, 404, w.Code)
		}
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/provider/v1/openapi.yaml", nil))
	require.Equal(t, openAPI, w.Body.Bytes())
	require.NotContains(t, w.Body.String(), "X-Fleet-Session")
}
