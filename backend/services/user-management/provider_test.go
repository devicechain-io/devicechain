// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base32"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/credential"
	"github.com/devicechain-io/dc-microservice/kv"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/devicechain-io/dc-microservice/secrets"
	dctest "github.com/devicechain-io/dc-microservice/test"
	"github.com/devicechain-io/dc-user-management/iam"
	"github.com/devicechain-io/dc-user-management/identity"
	"github.com/devicechain-io/dc-user-management/providerdb"
	"github.com/golang-jwt/jwt/v5"
	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

func TestProviderProfileSelection(t *testing.T) {
	env := map[string]string{}
	lookup := func(name string) (string, bool) { v, ok := env[name]; return v, ok }
	args := []string{"user-management"}
	cfg, err := selectProviderProfile(args, lookup)
	require.NoError(t, err)
	require.Nil(t, cfg)
	ms := newUserManagementForRoutes(t, "https://instance.example")
	registerOAuthHandlersIfEnabled()
	require.Equal(t, identity.TokenPath, registeredPattern(ms, identity.TokenPath))

	const valid = `{"issuer":"https://login.example"}`
	env[providerEnv] = valid
	_, err = selectProviderProfile(args, lookup)
	require.Error(t, err)
	for _, mode := range []string{"", "provider", "PROVIDER-IDENTITY", "unknown"} {
		env[profileEnv] = mode
		_, err = selectProviderProfile(args, lookup)
		require.Error(t, err, mode)
	}
	env[profileEnv] = "provider-identity"
	cfg, err = selectProviderProfile(args, lookup)
	require.NoError(t, err)
	require.Equal(t, "https://login.example", cfg.Issuer)
	_, err = selectProviderProfile(append(args, "break-glass"), lookup)
	require.Error(t, err)
	for _, conflict := range []string{"DC_SUPERUSER_PASSWORD", "DC_NATS_IDENTITY_PASSWORD", "DC_INSTANCE_ID", "DC_TENANT_ID", "DC_RDB_USER", "DC_PROFILER_ADDRESS"} {
		env[conflict] = "conflict"
		_, err = selectProviderProfile(args, lookup)
		require.Error(t, err, conflict)
		delete(env, conflict)
	}
	for _, raw := range []string{"", "null", "{}", valid + "{}",
		`{"issuer":"https://login.example","login":{}}`,
		`{"issuer":"https://login.example","login":{"clientId":"console"}}`,
		`{"issuer":"https://login.example","login":{"clientId":"console","callback":"http://console.example/cb"}}`,
		`{"issuer":"https://login.example","login":{"clientId":"console","callback":"https://console.example/cb","scopes":[]}}`,
		`{"issuer":"http://localhost"}`, `{"issuer":"https://user@localhost"}`} {
		env[providerEnv] = raw
		_, err = selectProviderProfile(args, lookup)
		require.Error(t, err, raw)
	}
	for _, field := range []string{"tenant", "tenantPurge", "auth", "seedClients", "grantTypes", "agentActuation", "rootKey", "nats", "invitations"} {
		env[providerEnv] = strings.TrimSuffix(valid, "}") + `,"` + field + `":{}}`
		_, err = selectProviderProfile(args, lookup)
		require.Error(t, err, field)
	}
}

func TestProviderDatabase(t *testing.T) {
	p := providerRuntime{issuer: "https://login.example"}
	require.True(t, p.acceptsDatabase("devicechain-provider-identity:v1:https://login.example"))
	for _, marker := range []string{"", "instance", "devicechain-provider-identity:v2:https://login.example", "devicechain-provider-identity:v1:https://other.example"} {
		require.False(t, p.acceptsDatabase(marker))
	}
}

func providerProjection(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	server := httptest.NewTLSServer(http.NotFoundHandler())
	defer server.Close()
	cert := server.TLS.Certificates[0]
	key, err := x509.MarshalPKCS8PrivateKey(cert.PrivateKey)
	require.NoError(t, err)
	crt := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]}))
	root := make([]byte, 32)
	_, err = rand.Read(root)
	require.NoError(t, err)
	for name, value := range map[string]string{
		"tls/tls.crt": crt, "tls/tls.key": string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key})),
		"db/host": "postgres", "db/port": "5432", "db/database": "identity", "db/username": "owner",
		"db/password": "db-secret", "db/ca.crt": crt, "broker/ca.crt": crt,
		"broker/app-password": "app-secret", "broker/identity-password": "session-secret",
		"root-key": base64.StdEncoding.EncodeToString(root),
	} {
		path := filepath.Join(dir, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte(value), 0o600))
	}
	return dir
}

func TestProviderInputs(t *testing.T) {
	dir := providerProjection(t)
	in, err := readProviderInputs(dir)
	require.NoError(t, err)
	b := in.cfg.Infrastructure.Nats
	require.True(t, b.Auth.IdentityAccount && b.Tls.Enabled)
	require.Equal(t, "devicechain-fleet-identity-nats", b.Hostname)
	require.EqualValues(t, 1, b.StreamReplicas)
	require.Equal(t, "verify-full", in.cfg.Persistence.Rdb.Configuration["sslMode"])
	for name, value := range map[string]string{
		"root-key": "", "broker/ca.crt": "invalid", "broker/app-password": "session-secret",
		"broker/identity-password": "", "db/port": "0", "db/password": "", "tls/tls.key": "bad",
	} {
		path := filepath.Join(dir, name)
		before, err := os.ReadFile(path)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path, []byte(value), 0o600))
		_, err = readProviderInputs(dir)
		require.Error(t, err, name)
		require.NoError(t, os.WriteFile(path, before, 0o600))
	}
}

func TestProviderRoutes(t *testing.T) {
	h, err := providerHandler(t.Context(), nil, nil)
	require.NoError(t, err)
	for _, path := range []string{
		"/graphql", "/admin/graphql", "/settings/graphql", "/sso/callback/tenant", "/sso/saml/tenant/acs", "/scim/v2/1/Users", "/branding/logo",
		"/provider/enroll", "/invitations", "/.well-known/oauth-authorization-server", "/metrics", "/readyz", auth.JWKSPath,
		auth.AreaServiceTokenPath, auth.ServiceTokenPath, identity.OpenIDPath, identity.AuthorizePath, identity.TokenPath, identity.UserinfoPath,
	} {
		for _, method := range []string{"GET", "POST"} {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(method, path, nil))
			require.Equal(t, 404, w.Code, "%s %s", method, path)
		}
	}
}

// newProviderRealm starts a broker from the chart's actual two-account TLS configuration
// and runs the migration chain on SQLite. The runtime it returns is not initialized.
func newProviderRealm(t *testing.T, ctx context.Context) (*providerRuntime, *rdb.RdbManager, *natsserver.Server) {
	t.Helper()
	dir := providerProjection(t)
	in, err := readProviderInputs(dir)
	require.NoError(t, err)
	t.Setenv("APP_PASSWORD", in.cfg.Infrastructure.Nats.Auth.Password)
	t.Setenv("IDENTITY_PASSWORD", in.password)
	raw, err := os.ReadFile("../../../deploy/helm/devicechain-fleet/files/identity-nats.conf")
	require.NoError(t, err)
	conf := strings.NewReplacer("/etc/broker", filepath.ToSlash(dir), "/data", filepath.ToSlash(dctest.JetStreamStoreDir(t))).Replace(string(raw))
	path := filepath.Join(dir, "nats.conf")
	require.NoError(t, os.WriteFile(path, []byte(conf), 0o600))
	opts, err := natsserver.ProcessConfigFile(path)
	require.NoError(t, err)
	opts.Host, opts.Port, opts.NoSigs = "127.0.0.1", -1, true
	srv, err := natsserver.NewServer(opts)
	require.NoError(t, err)
	go srv.Start()
	t.Cleanup(srv.Shutdown)
	require.True(t, srv.ReadyForConnections(10*time.Second))
	b := &in.cfg.Infrastructure.Nats
	b.Hostname, b.Port = opts.Host, uint32(srv.Addr().(*net.TCPAddr).Port)
	ms := &core.Microservice{
		InstanceId: in.database, FunctionalArea: "user-management", Deployed: true,
		InstanceConfiguration: in.cfg, Readiness: core.NewReadinessGate(),
	}
	ms.UseMetricsRegistry(prometheus.NewRegistry())
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, rdb.RegisterAuditJournal(db))
	sys := db.WithContext(core.WithSystemContext(ctx))
	require.NoError(t, sys.AutoMigrate(&rdb.AuditEvent{}, &rdb.PurgedTenant{}))
	for _, m := range providerdb.Migrations {
		require.NoError(t, m.Migrate(sys), m.ID)
	}
	return &providerRuntime{ms: ms, inputs: in, issuer: "https://login.example"}, &rdb.RdbManager{Database: db}, srv
}

// The realm has no way to create a link to an external identity provider, so finding one at
// startup means the database holds an instance's data, whatever the linked account is.
func TestProviderStartupRefusesALinkedAccount(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	p, db, _ := newProviderRealm(t, ctx)
	store := iam.NewStore(db)
	require.NoError(t, store.CreateIdentity(ctx, &iam.Identity{Email: "person@example.org", Enabled: true}))
	id, err := store.IdentityByEmail(ctx, "person@example.org")
	require.NoError(t, err)
	sys := db.Database.WithContext(core.WithSystemContext(ctx))
	require.NoError(t, store.CreateIdentityLink(ctx, &iam.IdentityLink{IdentityID: id.ID, ConnectionID: 1, Subject: "external"}))
	require.ErrorContains(t, p.initializeIdentity(ctx, db), "instance data in provider identity database")
	require.Nil(t, p.https)
	require.NoError(t, sys.Unscoped().Where("1 = 1").Delete(&iam.IdentityLink{}).Error)
	require.NoError(t, p.initializeIdentity(ctx, db), "the link was the only obstacle")
}

// Exercise the runtime from key creation through shutdown with no accounts and no client.
func TestProviderEmptyRealm(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	p, db, srv := newProviderRealm(t, ctx)
	ms, in, b := p.ms, p.inputs, &p.ms.InstanceConfiguration.Infrastructure.Nats
	sys := db.Database.WithContext(core.WithSystemContext(ctx))
	require.NoError(t, p.initializeIdentity(ctx, db))
	require.NoError(t, iam.NewStore(db).CheckProviderRealm(ctx, nil))
	var count int64
	require.NoError(t, sys.Table("iam_identities").Count(&count).Error)
	require.Zero(t, count)
	p.https.Addr = "127.0.0.1:0"
	p.ops = core.NewHttpServerForHandler(0, ms.OpsMux())
	require.NoError(t, p.start(ctx))
	defer func() {
		require.NoError(t, p.stop(ctx))
		require.NoError(t, p.terminate(ctx))
	}()
	for _, path := range []string{"/healthz", "/readyz", "/metrics", identity.OAuthJwksPath} {
		h := http.Handler(ms.OpsMux())
		if path == identity.OAuthJwksPath {
			h = p.https.Handler
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		require.Equal(t, 200, w.Code, path)
		if path == identity.OAuthJwksPath {
			require.Contains(t, w.Body.String(), "kid")
		}
	}
	tlsConfig, err := b.TLSConfig(b.Hostname)
	require.NoError(t, err)
	conn, err := nats.Connect(srv.ClientURL(), nats.Secure(tlsConfig), nats.UserInfo(messaging.IdentityLoginUser, in.password))
	require.NoError(t, err)
	defer conn.Close()
	js, err := conn.JetStream()
	require.NoError(t, err)
	var streams []string
	for name := range js.StreamNames() {
		streams = append(streams, name)
	}
	require.ElementsMatch(t, []string{"KV_" + kv.BucketRefreshTokens, "KV_" + kv.BucketOAuthCodes, "KV_" + kv.BucketMfaChallenges, "KV_" + messaging.CredentialAttemptsBucketName(in.database)}, streams)
	main, err := p.components[0].(*messaging.NatsManager).Conn().JetStream()
	require.NoError(t, err)
	streams = nil
	for name := range main.StreamNames() {
		streams = append(streams, name)
	}
	require.Equal(t, []string{"KV_" + messaging.LockBucketName(in.database)}, streams)
}

// Sign in through the served handler of the runtime itself: the configured client, real
// password and second-factor checks, the chart's broker and the published keys.
func TestProviderSignInRuntime(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	env := map[string]string{
		profileEnv:  "provider-identity",
		providerEnv: `{"issuer":"https://login.example.org","login":{"callback":"https://console.example/callback","clientId":"fleet-console"}}`,
	}
	cfg, err := selectProviderProfile([]string{"user-management"}, func(key string) (string, bool) {
		value, ok := env[key]
		return value, ok
	})
	require.NoError(t, err)
	require.NotNil(t, cfg.Login)
	login := cfg.Login

	// A configured client that nobody registered stops startup.
	p, db, _ := newProviderRealm(t, ctx)
	p.login = login
	require.ErrorContains(t, p.initializeIdentity(ctx, db), "provider sign-in")
	require.Nil(t, p.https)
	require.Nil(t, p.manager, "login requires the seeded client before signer creation")
	p.login = nil
	p.issuer = cfg.Issuer
	temporary := seedProviderClient(t, ctx, p, db)
	// The same registration is foreign data to a realm whose sign-in is off.
	require.ErrorContains(t, p.initializeIdentity(ctx, db), "unexpected OAuth client")
	p.login = login
	require.NoError(t, p.initializeIdentity(ctx, db))
	requireProviderSignIn(t, ctx, p, temporary)
}

const providerClientID, providerCallback = "fleet-console", "https://console.example/callback"

func seedProviderClient(t *testing.T, ctx context.Context, p *providerRuntime, db *rdb.RdbManager) string {
	t.Helper()
	store, err := secrets.NewFromConfig(ctx, p.ms.InstanceConfiguration.Infrastructure.Secrets, db.Database)
	require.NoError(t, err)
	operator := identity.ProviderOperator{
		DB: db.Database, Store: store, Issuer: p.issuer, Client: providerClientID, Callback: providerCallback,
		First: "person@example.org", Binding: "plan", Cluster: "cluster", Fingerprint: "fingerprint", Operator: "operator",
	}
	temporary := rand.Text()
	require.NoError(t, operator.Seed(ctx, "first", temporary, false))
	return temporary
}

// requireProviderSignIn starts an initialized runtime, enrolls one account and signs it in
// through the served handler, then stops the runtime.
func requireProviderSignIn(t *testing.T, ctx context.Context, p *providerRuntime, temporary string) {
	t.Helper()
	const clientID, callback = providerClientID, providerCallback
	const email, password = "person@example.org", "a long password"
	p.https.Addr = "127.0.0.1:0"
	p.ops = core.NewHttpServerForHandler(0, p.ms.OpsMux())
	require.NoError(t, p.start(ctx))
	defer func() {
		require.NoError(t, p.stop(ctx))
		require.NoError(t, p.terminate(ctx))
	}()

	type reply struct {
		Seed     string
		Recovery []string
	}
	enroll := func(password, code string) reply {
		body, err := json.Marshal(map[string]string{"Email": email, "Temporary": temporary, "Password": password, "Code": code})
		require.NoError(t, err)
		req := httptest.NewRequest("POST", p.issuer+"/provider/enroll", strings.NewReader(string(body)))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		p.https.Handler.ServeHTTP(w, req)
		require.Equal(t, http.StatusOK, w.Code)
		var result reply
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &result))
		return result
	}
	seed, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(enroll("", "").Seed)
	require.NoError(t, err)
	confirmed := enroll(password, credential.GenerateTOTP(seed, time.Now()))
	require.Len(t, confirmed.Recovery, identity.MfaRecoveryCodeCount)

	send := func(method, path string, form url.Values, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.Header.Set("Origin", p.issuer)
		for _, c := range cookies {
			r.AddCookie(c)
		}
		w := httptest.NewRecorder()
		p.https.Handler.ServeHTTP(w, r)
		return w
	}
	require.Equal(t, 200, send("GET", identity.OpenIDPath, nil).Code)
	for _, path := range []string{
		"/graphql", "/admin/graphql", "/.well-known/oauth-authorization-server", auth.JWKSPath,
		auth.ServiceTokenPath, auth.AreaServiceTokenPath, "/metrics", "/readyz",
	} {
		require.Equal(t, 404, send("POST", path, nil).Code, path)
	}

	verifier := strings.Repeat("v", 43)
	digest := sha256.Sum256([]byte(verifier))
	form := func(step string, more ...string) url.Values {
		v := url.Values{
			"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {callback}, "scope": {"openid"},
			"state": {"state"}, "nonce": {"nonce"}, "code_challenge_method": {"S256"},
			"code_challenge": {base64.RawURLEncoding.EncodeToString(digest[:])}, "step": {step},
		}
		for i := 0; i < len(more); i += 2 {
			v.Set(more[i], more[i+1])
		}
		return v
	}
	field := func(w *httptest.ResponseRecorder, name string) string {
		t.Helper()
		m := regexp.MustCompile(`name="` + name + `" value="([^"]+)"`).FindStringSubmatch(w.Body.String())
		require.Len(t, m, 2, w.Body.String())
		return m[1]
	}
	w := send("POST", identity.AuthorizePath, form("login", "email", email, "password", password))
	w = send("POST", identity.AuthorizePath, form("mfa", "challenge", field(w, "challenge"), "code", confirmed.Recovery[0]))
	consent := form("consent", "action", "allow", "continuation", field(w, "continuation"))
	w = send("POST", identity.AuthorizePath, consent, w.Result().Cookies()...)
	require.Equal(t, http.StatusFound, w.Code, w.Body.String())
	back, err := w.Result().Location()
	require.NoError(t, err)
	exchange := url.Values{
		"grant_type": {"authorization_code"}, "code": {back.Query().Get("code")}, "code_verifier": {verifier},
		"redirect_uri": {callback}, "client_id": {clientID},
	}
	w = send("POST", identity.TokenPath, exchange)
	require.Equal(t, 200, w.Code, w.Body.String())
	var tokens struct {
		IDToken string `json:"id_token"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &tokens))
	keys, err := auth.ParseJWKS(send("GET", identity.OAuthJwksPath, nil).Body.Bytes())
	require.NoError(t, err)
	require.Len(t, keys.Keys, 1)
	claims := jwt.MapClaims{}
	_, err = jwt.ParseWithClaims(tokens.IDToken, claims, func(*jwt.Token) (any, error) { return keys.Keys[0].PublicKey() },
		jwt.WithValidMethods([]string{"RS256"}), jwt.WithIssuer(p.issuer), jwt.WithAudience(clientID))
	require.NoError(t, err)
	require.Equal(t, email, claims["dc_principal"])
	standing, err := p.manager.IdentitySessionStanding(ctx, []identity.IdentitySession{{Principal: email, Sid: claims["sid"].(string)}})
	require.NoError(t, err)
	require.True(t, standing[0].Qualifies)
	require.Equal(t, auth.IdentityIncarnation(auth.SessionEpoch(claims["sep"].(string))), standing[0].Incarnation)
	require.Equal(t, 400, send("POST", identity.TokenPath, exchange).Code, "a spent code")
}

func TestProviderKeyEndpointReportsUnconfirmedKeys(t *testing.T) {
	for _, tc := range []struct {
		manager *identity.Manager
		status  int
	}{
		{identity.NewProviderManager(nil, nil, nil, nil, 0, 0, "https://login.example", nil), http.StatusServiceUnavailable},
		{identity.NewManager(nil, nil, nil, nil, 0, 0, "https://login.example", identity.BootstrapConfig{}, nil), http.StatusOK},
	} {
		mux := http.NewServeMux()
		registerPublicKeys(mux, tc.manager)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest(http.MethodGet, identity.OAuthJwksPath, nil))
		require.Equal(t, tc.status, w.Code)
	}
}

func TestProviderStartupRefusesOwnerBeforeConnecting(t *testing.T) {
	p, _, _ := newProviderRealm(t, t.Context())
	p.ms.InstanceConfiguration.Persistence.Rdb.Configuration["username"] = p.ms.InstanceId
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	require.ErrorContains(t, p.initialize(ctx), "runtime login")
	require.Nil(t, p.https)
}

func issuedLeaf(t *testing.T, host string) tls.Certificate {
	t.Helper()
	issue := func(tmpl, parent *x509.Certificate, signer *ecdsa.PrivateKey) (*x509.Certificate, *ecdsa.PrivateKey) {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		require.NoError(t, err)
		if parent == nil {
			parent, signer = tmpl, key
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, parent, &key.PublicKey, signer)
		require.NoError(t, err)
		cert, err := x509.ParseCertificate(der)
		require.NoError(t, err)
		return cert, key
	}
	from, until := time.Now().Add(-time.Hour), time.Now().Add(time.Hour)
	ca, caKey := issue(&x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: from, NotAfter: until,
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}, nil, nil)
	leaf, key := issue(&x509.Certificate{SerialNumber: big.NewInt(2), NotBefore: from, NotAfter: until, DNSNames: []string{host},
		BasicConstraintsValid: true, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}, ca, caKey)
	return tls.Certificate{Certificate: [][]byte{leaf.Raw, ca.Raw}, PrivateKey: key}
}

func TestProviderIssuerReadiness(t *testing.T) {
	const issuer = "https://example.com"
	for _, wrong := range []bool{false, true} {
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Host != "example.com" || r.URL.Path != identity.OpenIDPath {
				http.NotFound(w, r)
				return
			}
			value := issuer
			if wrong {
				value = "https://other.example"
			}
			json.NewEncoder(w).Encode(map[string]string{"issuer": value, "jwks_uri": issuer + identity.OAuthJwksPath})
		}))
		// The operator's CA issues a serving leaf that is not itself a CA.
		cert := issuedLeaf(t, "example.com")
		srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
		srv.StartTLS()
		defer srv.Close()
		raw, _ := json.Marshal([]any{issuer, cert.Certificate[0]})
		pin := fmt.Sprintf("%x", sha256.Sum256(raw))
		addr := srv.Listener.Addr().String()
		err := issuerReady(issuer, cert, pin, addr)
		if wrong {
			require.Error(t, err)
		} else {
			require.NoError(t, err)
		}
		require.Error(t, issuerReady(issuer, cert, "stale", addr))
	}
}
