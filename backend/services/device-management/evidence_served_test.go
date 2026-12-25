// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/devicechain-io/dc-microservice/controljournal/controltest"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/evidenceexport"
	"github.com/devicechain-io/dc-device-management/graphql"
	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/auth/authtest"
	"github.com/devicechain-io/dc-microservice/bulkevidence"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	gqlcore "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/secrets"
	"github.com/glebarez/sqlite"
	"github.com/golang-jwt/jwt/v5"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// These tests stand the evidence surfaces up the way production does (registerEvidence, the
// data plane's real GraphQL handler, the real bearer and audience checks, the real keyring
// over the real envelope-encrypting secret store) and drive them over HTTP with real signed
// tokens for two tenants. Only the evidence model is a fake: PostgreSQL capture is proven by
// the model package's tagged tests, and the bytes it hands over here are the core package's
// pinned v1 body, so the signature the keyring adds is the only thing verification decides.

type servedSource struct {
	body     string
	manifest bulkevidence.Manifest

	mu       sync.Mutex
	reads    []string
	captures []string
}

func (s *servedSource) FleetEvidenceStatus(ctx context.Context, token string) (string, error) {
	tenant, _ := core.TenantFromContext(ctx)
	s.mu.Lock()
	s.reads = append(s.reads, tenant+"/"+token)
	s.mu.Unlock()
	if tenant != "tenant-a" {
		return "", nil
	}
	switch token {
	case "change-1":
		return "OPEN", nil
	case "change-not-ready":
		return "OPEN", model.ErrFleetEvidenceNotReady
	default:
		return "", nil
	}
}

func (s *servedSource) WriteFleetEvidenceBody(ctx context.Context, token, issuer string, w io.Writer) (bulkevidence.BodySummary, error) {
	tenant, _ := core.TenantFromContext(ctx)
	s.mu.Lock()
	s.captures = append(s.captures, tenant+"/"+token)
	s.mu.Unlock()
	if tenant != "tenant-a" || token != "change-1" {
		return bulkevidence.BodySummary{}, gorm.ErrRecordNotFound
	}
	body := strings.ReplaceAll(s.body, "instance-1", issuer)
	if _, err := io.WriteString(w, body); err != nil {
		return bulkevidence.BodySummary{}, err
	}
	m := s.manifest
	return bulkevidence.BodySummary{IssuerID: issuer, TenantID: m.TenantID, ChangeToken: m.ChangeToken,
		CapturedAt: m.CapturedAt, Counts: m.Counts, BodyBytes: int64(len(body)),
		BodySHA256: fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(body)))}, nil
}

type servedStanding struct{ members map[string]bool }

// PrincipalSessionStanding is what the evidence surfaces ask: every served access token
// names a sign-in, and a pair without one never qualifies.
func (s servedStanding) PrincipalSessionStanding(ctx context.Context, sessions []model.PrincipalSession, authorities []string) (map[model.PrincipalSession]bool, error) {
	tenant, _ := core.TenantFromContext(ctx)
	out := map[model.PrincipalSession]bool{}
	for _, p := range sessions {
		out[p] = s.members[tenant+"/"+p.Principal] && p.Sid == "sid-"+p.Principal && len(authorities) == 2
	}
	return out, nil
}

func (s servedStanding) PrincipalStanding(ctx context.Context, principals, authorities []string) (map[string]bool, error) {
	tenant, _ := core.TenantFromContext(ctx)
	out := map[string]bool{}
	for _, p := range principals {
		out[p] = s.members[tenant+"/"+p] && len(authorities) == 2
	}
	return out, nil
}

type nopRecorder struct{}

func (nopRecorder) Record(auth.Plane, auth.AudienceClass, auth.AudienceVerdict) {}

type servedInstance struct {
	t      *testing.T
	srv    *httptest.Server
	key    *rsa.PrivateKey
	source *servedSource
}

func newServedInstance(t *testing.T) *servedInstance {
	t.Helper()
	vector, err := os.ReadFile("../../core/bulkevidence/golden_test.go")
	if err != nil {
		t.Fatal(err)
	}
	_, wire, _ := strings.Cut(string(vector), "const goldenBundle = `")
	body, tail, ok := strings.Cut(wire, "{\"manifest\":")
	if !ok {
		t.Fatal("missing pinned evidence fixture")
	}
	trailer, _, _ := strings.Cut("{\"manifest\":"+tail, "\n")
	var pinned bulkevidence.Trailer
	if err := json.Unmarshal([]byte(trailer), &pinned); err != nil {
		t.Fatal(err)
	}
	source := &servedSource{body: body, manifest: pinned.Manifest}

	db, err := gorm.Open(sqlite.Open("file::memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	controltest.Tables(t, db)
	pool, _ := db.DB()
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = pool.Close() })
	if err := rdb.RegisterTenantScoping(db); err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&secrets.Secret{}); err != nil {
		t.Fatal(err)
	}
	root := make([]byte, 32)
	_, _ = rand.Read(root)
	kek, err := secrets.NewInstanceKeyProvider(root)
	if err != nil {
		t.Fatal(err)
	}
	spool, err := evidenceexport.OpenSpool(t.TempDir(), evidenceexport.MinSpoolBytes)
	if err != nil {
		t.Fatal(err)
	}
	key, err := auth.GenerateKeyPair()
	if err != nil {
		t.Fatal(err)
	}
	gate := core.NewReadinessGate()
	policy, err := auth.NewPlanePolicy(config.TokenAudienceConfiguration{Enforcement: "enforce"}, "device-management", nopRecorder{})
	if err != nil {
		t.Fatal(err)
	}
	gate.SetAudiencePolicy(policy)
	gate.MarkReady(auth.NewValidator(&key.PublicKey))

	mux := http.NewServeMux()
	standing := servedStanding{members: map[string]bool{"tenant-a/alice": true, "tenant-b/bob": true}}
	svc := registerEvidence(mux, evidenceDeps{
		store: secrets.NewStore(db, kek), source: source, spool: spool, gate: gate,
		tenantActive: func(context.Context, string) bool { return true },
		standing:     func() model.PrincipalSessionStandingChecker { return standing },
	})
	mux.Handle("/graphql", gqlcore.NewHttpHandler(gqlcore.MustParseSchema(graphql.SchemaContent,
		&graphql.SchemaResolver{EvidenceExport: svc}), nil, gate))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &servedInstance{t: t, srv: srv, key: key, source: source}
}

func (s *servedInstance) token(kind, tenant, user string, authorities ...string) string {
	s.t.Helper()
	c := &auth.Claims{Tenant: tenant, Username: user, TokenType: kind, Authorities: authorities,
		SessionID:        auth.SessionID("sid-" + user),
		RegisteredClaims: jwt.RegisteredClaims{Subject: user, ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour))}}
	raw, err := jwt.NewWithClaims(jwt.SigningMethodRS256, c).SignedString(s.key)
	if err != nil {
		s.t.Fatal(err)
	}
	return raw
}

func (s *servedInstance) access(tenant, user string) string {
	return s.token(auth.TokenTypeAccess, tenant, user, string(auth.DeviceRead), string(auth.FleetExportEvidence))
}

func (s *servedInstance) identity(authorities ...string) string {
	return s.token(auth.TokenTypeIdentity, "", "operator", authorities...)
}

// graphQL posts a document and returns the decoded response and the status.
func (s *servedInstance) graphQL(path, bearer, document string) (int, map[string]any) {
	s.t.Helper()
	raw, _ := json.Marshal(map[string]any{"query": document})
	r, _ := http.NewRequest(http.MethodPost, s.srv.URL+path, bytes.NewReader(raw))
	r.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		r.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		s.t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func (s *servedInstance) get(route, bearer string) (*http.Response, []byte) {
	s.t.Helper()
	r, _ := http.NewRequest(http.MethodGet, s.srv.URL+route, nil)
	if bearer != "" {
		r.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		s.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp, raw
}

const (
	trustQuery = `{ bulkChangeEvidenceTrust { issuerId document } }`
	initDoc    = `mutation { initializeBulkChangeEvidenceIssuer }`
	metaQuery  = `{ bulkChangeEvidenceExport(token: "change-1") { ready formatVersions evidenceState downloadRoute code } }`
)

func gqlErrors(out map[string]any) string {
	errs, _ := out["errors"].([]any)
	var msgs []string
	for _, e := range errs {
		m, _ := e.(map[string]any)
		msg, _ := m["message"].(string)
		msgs = append(msgs, msg)
	}
	return strings.Join(msgs, "; ")
}

// The whole served path, end to end: the operator initializes the issuer and publishes trust
// on the admin plane; alice (tenant-a) sees her change ready and downloads it from the route
// the metadata named; the file verifies offline against the operator's trust for tenant-a,
// and not for tenant-b. Bob (tenant-b) holds both authorities in his own tenant, and alice's
// token is still absent for him: null metadata, EVIDENCE_NOT_FOUND, and no capture or
// signature on tenant-b's behalf.
func TestServedEvidenceEndToEndWithTwoTenants(t *testing.T) {
	s := newServedInstance(t)
	op := s.identity(string(auth.SettingsRead), string(auth.SettingsWrite))

	// Nothing is served before the operator initializes, and the tenant path creates nothing.
	if resp, raw := s.get("/bulk-change-evidence?token=change-1", s.access("tenant-a", "alice")); resp.StatusCode != http.StatusServiceUnavailable ||
		strings.TrimSpace(string(raw)) != "EVIDENCE_UNAVAILABLE" {
		t.Fatalf("download before initialization = %d %q", resp.StatusCode, raw)
	}
	if _, out := s.graphQL("/admin/graphql", op, trustQuery); !strings.Contains(gqlErrors(out), "not initialized") {
		t.Fatalf("trust before initialization = %v", out)
	}

	_, out := s.graphQL("/admin/graphql", op, initDoc)
	issuer, _ := out["data"].(map[string]any)["initializeBulkChangeEvidenceIssuer"].(string)
	if issuer == "" {
		t.Fatalf("initialize = %v", out)
	}
	_, out = s.graphQL("/admin/graphql", op, trustQuery)
	published, _ := out["data"].(map[string]any)["bulkChangeEvidenceTrust"].(map[string]any)
	if published["issuerId"] != issuer {
		t.Fatalf("trust = %v", out)
	}
	trust, err := bulkevidence.ParseTrust(strings.NewReader(published["document"].(string)))
	if err != nil {
		t.Fatal(err)
	}

	_, out = s.graphQL("/graphql", s.access("tenant-a", "alice"), metaQuery)
	meta, _ := out["data"].(map[string]any)["bulkChangeEvidenceExport"].(map[string]any)
	if meta["ready"] != true || meta["code"] != nil || meta["evidenceState"] != "OPEN" ||
		fmt.Sprint(meta["formatVersions"]) != "[1]" || meta["downloadRoute"] != "/api/device-management/bulk-change-evidence?token=change-1" {
		t.Fatalf("alice's metadata = %v", out)
	}
	// The front ends strip /api/device-management and keep the query (pinned by the chart's
	// routing tests); the service is asked for the rest.
	route, _ := url.Parse(meta["downloadRoute"].(string))
	resp, raw := s.get(strings.TrimPrefix(route.Path, "/api/device-management")+"?"+route.RawQuery, s.access("tenant-a", "alice"))
	if resp.StatusCode != http.StatusOK || resp.ContentLength != int64(len(raw)) {
		t.Fatalf("alice's download = %d, %d of %d bytes: %q", resp.StatusCode, len(raw), resp.ContentLength, raw)
	}
	result, err := bulkevidence.Verify(bytes.NewReader(raw), trust,
		bulkevidence.Expected{IssuerID: issuer, TenantID: "tenant-a", ChangeToken: "change-1"})
	if err != nil || result.Manifest.TenantID != "tenant-a" {
		t.Fatalf("the served file does not verify: %+v, %v", result, err)
	}
	if _, err := bulkevidence.Verify(bytes.NewReader(raw), trust, bulkevidence.Expected{IssuerID: issuer, TenantID: "tenant-b"}); err == nil {
		t.Fatal("tenant-a's file verified as tenant-b's")
	}

	s.source.mu.Lock()
	s.source.captures = nil
	s.source.mu.Unlock()
	_, out = s.graphQL("/graphql", s.access("tenant-b", "bob"), metaQuery)
	if data, _ := out["data"].(map[string]any); data == nil || data["bulkChangeEvidenceExport"] != nil || gqlErrors(out) != "" {
		t.Fatalf("bob's metadata for tenant-a's change = %v", out)
	}
	resp, raw = s.get("/bulk-change-evidence?token=change-1", s.access("tenant-b", "bob"))
	if resp.StatusCode != http.StatusNotFound || strings.TrimSpace(string(raw)) != "EVIDENCE_NOT_FOUND" {
		t.Fatalf("bob's download of tenant-a's change = %d %q", resp.StatusCode, raw)
	}
	s.source.mu.Lock()
	captures := s.source.captures
	s.source.mu.Unlock()
	if len(captures) != 0 {
		t.Fatalf("bob's request reached a capture: %v", captures)
	}
}

func TestServedEvidenceMetadataRefusesAnIneligibleChange(t *testing.T) {
	s := newServedInstance(t)
	const query = `{ bulkChangeEvidenceExport(token: "change-not-ready") { ready code downloadRoute } }`
	status, out := s.graphQL("/graphql", s.access("tenant-a", "alice"), query)
	data, _ := out["data"].(map[string]any)
	meta, _ := data["bulkChangeEvidenceExport"].(map[string]any)
	route, hasRoute := meta["downloadRoute"]
	if status != http.StatusOK || gqlErrors(out) != "" || meta["ready"] != false ||
		meta["code"] != "EVIDENCE_NOT_READY" || !hasRoute || route != nil {
		t.Fatalf("ineligible change metadata = %d %v, want ready:false, code EVIDENCE_NOT_READY, and downloadRoute:null", status, out)
	}
}

// What a tenant credential can do to operator trust: nothing. Even a token holding "*" is
// refused at the admin plane's door, so it neither reads the trust nor initializes the issuer,
// and an operator identity token is refused on the tenant download.
func TestTenantCredentialsCannotReachOperatorTrust(t *testing.T) {
	s := newServedInstance(t)
	star := s.token(auth.TokenTypeAccess, "tenant-a", "alice", "*")
	for _, doc := range []string{trustQuery, initDoc} {
		status, out := s.graphQL("/admin/graphql", star, doc)
		if status != http.StatusUnauthorized || out["data"] != nil {
			t.Fatalf("a tenant token on the admin plane = %d %v", status, out)
		}
	}
	// Nothing was initialized: the operator's own read still says so.
	if _, out := s.graphQL("/admin/graphql", s.identity(string(auth.SettingsRead)), trustQuery); !strings.Contains(gqlErrors(out), "not initialized") {
		t.Fatalf("a refused tenant call initialized the issuer: %v", out)
	}
	// An identity token without settings:write cannot initialize either.
	if _, out := s.graphQL("/admin/graphql", s.identity(string(auth.SettingsRead)), initDoc); gqlErrors(out) == "" {
		t.Fatalf("initialize without settings:write = %v", out)
	}
	// And the operator's identity token is not a tenant credential.
	if resp, _ := s.get("/bulk-change-evidence?token=change-1", s.identity("*")); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("an identity token on the download = %d", resp.StatusCode)
	}
	if status, out := s.graphQL("/graphql", s.identity("*"), metaQuery); status != http.StatusUnauthorized && gqlErrors(out) == "" {
		t.Fatalf("an identity token on the metadata = %d %v", status, out)
	}
}

// A token without fleet:export-evidence, or whose standing is gone, is refused on both tenant
// surfaces through the real handlers, and nothing is read.
func TestServedRefusalsReadNothing(t *testing.T) {
	s := newServedInstance(t)
	for name, bearer := range map[string]string{
		"no export grant":  s.token(auth.TokenTypeAccess, "tenant-a", "alice", string(auth.DeviceRead)),
		"not a member now": s.access("tenant-a", "mallory"),
	} {
		if _, out := s.graphQL("/graphql", bearer, metaQuery); gqlErrors(out) == "" {
			t.Errorf("%s: metadata answered %v", name, out)
		}
		if resp, raw := s.get("/bulk-change-evidence?token=change-1", bearer); resp.StatusCode != http.StatusForbidden {
			t.Errorf("%s: download = %d %q", name, resp.StatusCode, raw)
		}
	}
	s.source.mu.Lock()
	defer s.source.mu.Unlock()
	if len(s.source.reads)+len(s.source.captures) != 0 {
		t.Fatalf("refused callers reached reads=%v captures=%v", s.source.reads, s.source.captures)
	}
}

// The download's bearer is the data plane's: real tokens, the audience policy, and responses
// that do not tell an invalid token from a refused audience.
func TestEvidenceBearerHTTPContract(t *testing.T) {
	authtest.RunBearerCases(t, auth.PlaneGraphQL, func(t *testing.T, c authtest.BearerCase) string {
		gate := core.NewReadinessGate()
		gate.SetAudiencePolicy(c.Policy)
		if c.Validator != nil {
			gate.MarkReady(c.Validator)
		}
		svc := evidenceexport.New(evidenceexport.Options{})
		r := httptest.NewRequest(http.MethodGet, evidenceexport.DownloadPath+"?token=change", nil)
		if c.Header != "" {
			r.Header.Set("Authorization", c.Header)
		}
		w := httptest.NewRecorder()
		svc.Handler(evidenceBearer(gate)).ServeHTTP(w, r)
		want := http.StatusUnauthorized
		if c.Outcome == "valid" {
			// The bearer table's valid token holds no evidence authority.
			want = http.StatusForbidden
		}
		if w.Code != want {
			t.Errorf("response = %d %q, want %d", w.Code, w.Body.String(), want)
		}
		return authtest.Response(w.Code, w.Header(), w.Body.String())
	})
}
