// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/devicechain-io/dc-fleet/schema"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/glebarez/sqlite"
	"github.com/golang-jwt/jwt/v5"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestPackagedConsoleStartup(t *testing.T) {
	const origin = "https://fleet.example.org"
	const callback = origin + "/auth/callback/builtin"
	key, err := auth.GenerateKeyPair()
	require.NoError(t, err)
	jwks, err := auth.BuildJWKS([]*rsa.PublicKey{&key.PublicKey})
	require.NoError(t, err)
	credential := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
	mux := http.NewServeMux()
	server := httptest.NewTLSServer(mux)
	t.Cleanup(server.Close)
	issuer := server.URL
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]string{"issuer": issuer, "jwks_uri": issuer + "/oauth/jwks", "authorization_endpoint": issuer + "/oauth/authorize", "token_endpoint": issuer + "/oauth/token", "userinfo_endpoint": issuer + "/oauth/userinfo"})
	})
	mux.HandleFunc("GET /oauth/jwks", func(w http.ResponseWriter, r *http.Request) { w.Write(jwks) })
	mux.HandleFunc("POST /private/fleet/standing", func(w http.ResponseWriter, r *http.Request) {
		var q struct{ Client, Callback, Principal, Sid, Incarnation string }
		if json.NewDecoder(r.Body).Decode(&q) != nil || q.Client != "fleet" || q.Callback != callback || r.Header.Get("Authorization") != "Bearer "+credential {
			w.WriteHeader(403)
			return
		}
		if q.Principal == "" {
			w.Write([]byte("registered"))
			return
		}
		if q.Principal == "operator" && q.Sid == "session" && q.Incarnation == auth.IdentityIncarnation("epoch") {
			w.Write([]byte("active"))
			return
		}
		w.Write([]byte("revoked"))
	})
	mux.HandleFunc("POST /oauth/token", func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("client_id") != "fleet" || r.FormValue("redirect_uri") != callback {
			w.WriteHeader(400)
			return
		}
		now := time.Now().Unix()
		token := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{"iss": issuer, "sub": "opaque", "aud": "fleet", "iat": now, "exp": now + 60, "nonce": r.FormValue("code"), "dc_principal": "operator", "sid": "session", "sep": "epoch", "amr": auth.AmrPasswordOTP(), "auth_time": now, "mfa_time": now})
		token.Header["kid"] = auth.Thumbprint(&key.PublicKey)
		signed, err := token.SignedString(key)
		if err != nil {
			t.Error(err)
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"access_token": "ignored", "token_type": "Bearer", "id_token": signed})
	})
	t.Setenv("DC_PROVIDER_OIDC_CLIENT_ID", "fleet")
	t.Setenv("DC_PROVIDER_ORIGIN", origin)
	t.Setenv("DC_PROVIDER_SESSION_KEY", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	t.Setenv("DC_PROVIDER_STANDING", credential)
	files := fstest.MapFS{"builtin.crt": {Data: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})}, "managed.json": {Data: []byte("[]")}, "index.html": {Data: []byte("console")}}
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { pool.Close() })
	t.Setenv("DC_PROVIDER_ISSUER", issuer)
	t.Setenv("DC_PROVIDER_RELEASE", "v2.0.0")
	t.Setenv("DC_PROVIDER_DB_DSN", "fixture")
	t.Setenv("DC_PROVIDER_TLS_CERT", "cert")
	t.Setenv("DC_PROVIDER_TLS_KEY", "key")
	start := func() (http.Handler, error) {
		var handler http.Handler
		err := serve(serverRuntime{
			open: func(string) (*gorm.DB, func(), error) { return db, func() {}, nil },
			listen: func(server *http.Server, cert, key string) error {
				handler = server.Handler
				return nil
			},
			assets: files, trust: files, standingURL: issuer,
		})
		return handler, err
	}
	_, err = start()
	require.ErrorContains(t, err, "migration")
	for _, m := range schema.Migrations {
		if m.ID == "20270407000001" {
			require.NoError(t, m.Migrate(db))
		}
	}
	for name, reason := range map[string]string{"builtin.crt": "CA", "managed.json": "managed", "index.html": "index"} {
		old := files[name]
		delete(files, name)
		_, err = start()
		require.ErrorContains(t, err, reason)
		files[name] = old
	}
	files["managed.json"].Data = []byte(`[{"Issuer":"` + issuer + `","Kids":["key"]}]`)
	_, err = start()
	require.ErrorContains(t, err, "managed instance issuer")
	files["managed.json"].Data = []byte("[]")
	for _, tc := range []struct{ name, value, reason string }{
		{"DC_PROVIDER_OIDC_CLIENT_ID", "wrong", "seeded client"},
		{"DC_PROVIDER_ORIGIN", "https://other.example.org", "callback"},
		{"DC_PROVIDER_STANDING", base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{2}, 32)), "standing"},
		{"DC_PROVIDER_SESSION_KEY", "missing", "SESSION_KEY"},
		{"DC_PROVIDER_EXTERNAL_ISSUER", "https://external.example.org", "external.json"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(tc.name, tc.value)
			_, err := start()
			require.ErrorContains(t, err, tc.reason)
		})
	}
	// A second issuer must prove its own exact pins and callback. Reuse
	// the TLS fixture host with a distinct issuer path and signing key.
	externalKey, err := auth.GenerateKeyPair()
	require.NoError(t, err)
	externalKeys, err := auth.BuildJWKS([]*rsa.PublicKey{&externalKey.PublicKey})
	require.NoError(t, err)
	external := issuer + "/external"
	mux.HandleFunc("GET /external/discovery", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]string{"issuer": external, "jwks_uri": external + "/keys", "authorization_endpoint": external + "/login", "token_endpoint": external + "/token"})
	})
	mux.HandleFunc("GET /external/keys", func(w http.ResponseWriter, r *http.Request) { w.Write(externalKeys) })
	t.Setenv("DC_PROVIDER_EXTERNAL_ISSUER", external)
	t.Setenv("DC_PROVIDER_EXTERNAL_CLIENT_ID", "second")
	files["external.crt"] = files["builtin.crt"]
	pins := map[string]string{"DiscoveryURL": external + "/discovery", "JWKSURL": external + "/keys", "AuthorizationURL": external + "/login", "TokenURL": external + "/token", "Callback": callback}
	files["external.json"] = &fstest.MapFile{}
	files["external.json"].Data, err = json.Marshal(pins)
	require.NoError(t, err)
	_, err = start()
	require.ErrorContains(t, err, "external pins or callback")
	pins["Callback"] = origin + "/auth/callback/external"
	files["external.json"].Data, err = json.Marshal(pins)
	require.NoError(t, err)
	h, err := start()
	require.NoError(t, err)
	require.NotNil(t, h)
	call := func(method, path string, cookie *http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, origin+path, nil)
		req.Header.Set("Origin", origin)
		if cookie != nil {
			req.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	require.Equal(t, "console", call("GET", "/", nil).Body.String())
	second, err := url.Parse(call("POST", "/auth/login/external", nil).Header().Get("Location"))
	require.NoError(t, err)
	require.Equal(t, pins["Callback"], second.Query().Get("redirect_uri"))
	require.Equal(t, "second", second.Query().Get("client_id"))
	login := call("POST", "/auth/login/builtin", nil)
	loc, err := url.Parse(login.Header().Get("Location"))
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(loc.String(), issuer+"/oauth/authorize?"))
	q := loc.Query()
	require.Equal(t, callback, q.Get("redirect_uri"))
	result := call("GET", "/auth/callback/builtin?state="+q.Get("state")+"&code="+q.Get("nonce"), login.Result().Cookies()[0])
	require.Equal(t, "/?signin=complete", result.Header().Get("Location"))
	require.Contains(t, call("GET", "/auth/session", result.Result().Cookies()[0]).Body.String(), "operator")
}

func TestConsoleServingPin(t *testing.T) {
	const issuer = "https://issuer.example"
	leaf := []byte("leaf")
	data := map[string][]byte{"builtin.crt": []byte("ca"), "managed.json": []byte("[]"), "external.crt": []byte("ca2"), "external.json": []byte("pins")}
	files := fstest.MapFS{}
	for name, b := range data {
		files[name] = &fstest.MapFile{Data: b}
	}
	raw, _ := json.Marshal([]any{issuer, leaf, data})
	pin := fmt.Sprintf("%x", sha256.Sum256(raw))
	require.NoError(t, verifyServingPin(issuer, leaf, files, true, pin))
	require.Error(t, verifyServingPin("other", leaf, files, true, pin))
	require.Error(t, verifyServingPin(issuer, []byte("other"), files, true, pin))
	for name, b := range data {
		files[name].Data = []byte("changed")
		require.Error(t, verifyServingPin(issuer, leaf, files, true, pin), name)
		files[name].Data = b
	}
}
