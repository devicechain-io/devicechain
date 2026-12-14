// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package svcclient

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
)

// mintServer stands in for user-management's mint endpoint: it verifies the shared
// secret and returns a canned token, counting how many times it is hit so a test
// can assert the client caches.
func mintServer(t *testing.T, secret string, mints *int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != auth.ServiceTokenPath {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		if r.Header.Get(auth.ServiceSecretHeader) != secret {
			http.Error(w, "bad secret", http.StatusUnauthorized)
			return
		}
		atomic.AddInt32(mints, 1)
		var req auth.ServiceTokenRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		_ = json.NewEncoder(w).Encode(auth.ServiceTokenResponse{
			Token:     "minted-for-" + req.Subject,
			ExpiresAt: 1 << 40, // far future so the cache holds across calls
		})
	}))
}

// clientFor builds a Client whose mint endpoint points at srv.
func clientFor(srv *httptest.Server, secret string) *Client {
	host, portStr, _ := net.SplitHostPort(srv.Listener.Addr().String())
	port, _ := strconv.Atoi(portStr)
	return New(config.UserManagementConfiguration{Hostname: host, Port: uint32(port), InternalPort: uint32(port)}, secret, "command-delivery", []string{string(auth.DeviceRead)})
}

func TestQuery_MintsThenCachesAndPassesAuth(t *testing.T) {
	var mints int32
	mint := mintServer(t, "shh", &mints)
	defer mint.Close()

	var gotAuth, gotTenant string
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotTenant = r.Header.Get(auth.ServiceTenantHeader)
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"device": map[string]any{"token": "dev-1"}}})
	}))
	defer target.Close()

	c := clientFor(mint, "shh")
	var out struct {
		Device *struct{ Token string } `json:"device"`
	}
	if err := c.Query(context.Background(), target.URL, "tenant-a", "query{device{token}}", nil, &out); err != nil {
		t.Fatalf("Query: %v", err)
	}
	if out.Device == nil || out.Device.Token != "dev-1" {
		t.Fatalf("unexpected data: %+v", out)
	}
	if gotAuth != "Bearer minted-for-command-delivery" {
		t.Fatalf("target did not receive the minted bearer: %q", gotAuth)
	}
	if gotTenant != "tenant-a" {
		t.Fatalf("target did not receive the tenant header: %q", gotTenant)
	}

	// A second call reuses the cached token — the mint endpoint is not hit again.
	if err := c.Query(context.Background(), target.URL, "tenant-a", "query{device{token}}", nil, &out); err != nil {
		t.Fatalf("second Query: %v", err)
	}
	if n := atomic.LoadInt32(&mints); n != 1 {
		t.Fatalf("expected exactly one mint (cached thereafter), got %d", n)
	}
}

func TestQueryWithServiceTokenUsesOnlyExplicitCredential(t *testing.T) {
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer local-evidence-token" || r.Header.Get(auth.ServiceTenantHeader) != "acme" {
			http.Error(w, "missing explicitly issued credential or tenant", http.StatusForbidden)
			return
		}
		_, _ = w.Write([]byte(`{"data":{"observed":true}}`))
	}))
	t.Cleanup(peer.Close)
	client := NewExplicitToken(auth.ReadinessCaller)
	var out struct{ Observed bool }
	if err := client.QueryWithServiceToken(t.Context(), peer.URL, "acme", `{ observed }`, nil, &out, "local-evidence-token"); err != nil || !out.Observed {
		t.Fatalf("explicit credential query returned %+v, %v", out, err)
	}
	if err := client.QueryWithServiceToken(t.Context(), peer.URL, "acme", `{ observed }`, nil, &out, ""); err != ErrServiceToken {
		t.Fatalf("empty credential query returned %v, want %v", err, ErrServiceToken)
	}
	if err := client.Query(t.Context(), peer.URL, "acme", `{ observed }`, nil, &out); !errors.Is(err, ErrServiceToken) {
		t.Fatalf("an explicit-token client minted or sent without a credential: %v", err)
	}
}

func TestQueryReturnsTypedStatusForServiceTokenCeilingRefusal(t *testing.T) {
	const refusal = `{"code":"SERVICE_TOKEN_CEILING_VIOLATION","message":"request exceeds the caller's service-token authority ceiling"}`
	mint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != auth.ServiceTokenPath {
			t.Errorf("unexpected request to %s after mint refusal", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(refusal))
	}))
	defer mint.Close()

	// v1.11's client surfaces a non-200 mint response without decoding the body.
	err := clientFor(mint, "shh").Query(context.Background(), mint.URL+"/graphql", "tenant-a", "query{x}", nil, nil)
	var status *StatusError
	if !errors.Is(err, ErrServiceToken) || !errors.As(err, &status) ||
		status.Status != http.StatusForbidden || status.Body != refusal {
		t.Fatalf("Query returned %v, want a mint StatusError with HTTP 403 and body %s", err, refusal)
	}
}

func TestCachedTokenOnlyUsesTheCacheWithoutMinting(t *testing.T) {
	var mints int32
	mint := mintServer(t, "shh", &mints)
	defer mint.Close()
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":{}}`))
	}))
	defer target.Close()

	c := clientFor(mint, "shh")
	ctx := context.Background()
	query := func(ctx context.Context) error {
		return c.QueryOnBehalfOfScopedCaller(ctx, target.URL, "tenant-a", "query{x}", nil, nil)
	}
	cachedOnly := WithCachedTokenOnly(ctx)
	if err := query(cachedOnly); !errors.Is(err, ErrServiceToken) || atomic.LoadInt32(&mints) != 0 {
		t.Fatalf("cold cache-only query: error = %v, mints = %d", err, atomic.LoadInt32(&mints))
	}
	if err := query(ctx); err != nil {
		t.Fatalf("query warming the cache: %v", err)
	}
	if err := query(cachedOnly); err != nil {
		t.Fatalf("warm cache-only query: %v", err)
	}
	if n := atomic.LoadInt32(&mints); n != 1 {
		t.Fatalf("got %d mints, want one from the ordinary query", n)
	}
}

func TestQuery_FailsClosedWithoutSecret(t *testing.T) {
	var mints int32
	mint := mintServer(t, "shh", &mints)
	defer mint.Close()

	c := clientFor(mint, "") // no configured secret
	err := c.Query(context.Background(), mint.URL, "tenant-a", "query{x}", nil, nil)
	if err == nil {
		t.Fatal("Query succeeded with no service secret configured")
	}
	if atomic.LoadInt32(&mints) != 0 {
		t.Fatal("minting was attempted despite an empty secret")
	}
}

func TestQuery_MissingTenantRejected(t *testing.T) {
	var mints int32
	mint := mintServer(t, "shh", &mints)
	defer mint.Close()
	c := clientFor(mint, "shh")
	err := c.Query(context.Background(), mint.URL, "  ", "query{x}", nil, nil)
	if err == nil {
		t.Fatal("Query accepted an empty tenant")
	}
	if !strings.Contains(err.Error(), "tenant is required") {
		t.Fatalf("wrong error for empty tenant: %v", err)
	}
	if atomic.LoadInt32(&mints) != 0 {
		t.Fatal("minting was attempted for a request rejected before auth")
	}
}

// A token whose expiry falls inside the refresh skew is never cached — each call
// re-mints. This pins the skew arithmetic: a sign flip would silently either serve
// expired tokens or (as here) fail to re-mint, and this test would catch the latter.
func TestQuery_RemintsWhenTokenNearsExpiry(t *testing.T) {
	var mints int32
	mint := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&mints, 1)
		var req auth.ServiceTokenRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		// Expire 30s out — inside svcclient's 60s refresh skew, so it is never cached.
		_ = json.NewEncoder(w).Encode(auth.ServiceTokenResponse{
			Token:     "near-expiry",
			ExpiresAt: time.Now().Unix() + 30,
		})
	}))
	defer mint.Close()
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{}})
	}))
	defer target.Close()

	c := clientFor(mint, "shh")
	for i := 0; i < 2; i++ {
		if err := c.Query(context.Background(), target.URL, "tenant-a", "query{x}", nil, nil); err != nil {
			t.Fatalf("Query %d: %v", i, err)
		}
	}
	if n := atomic.LoadInt32(&mints); n != 2 {
		t.Fatalf("expected a re-mint per call for a near-expiry token, got %d mints", n)
	}
}

// A mint that returns a non-200 (here, the wrong-secret 401) surfaces as an error
// from Query rather than a silent empty token.
func TestQuery_MintRejectionSurfaces(t *testing.T) {
	var mints int32
	mint := mintServer(t, "right", &mints)
	defer mint.Close()
	c := clientFor(mint, "wrong")
	if err := c.Query(context.Background(), mint.URL, "tenant-a", "query{x}", nil, nil); err == nil {
		t.Fatal("Query succeeded despite the mint rejecting the secret")
	}
	if atomic.LoadInt32(&mints) != 0 {
		t.Fatal("mint counter advanced despite a rejected secret")
	}
}

func TestQuery_SurfacesGraphQLErrors(t *testing.T) {
	var mints int32
	mint := mintServer(t, "shh", &mints)
	defer mint.Close()
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"errors": []map[string]any{{"message": "unauthorized"}}})
	}))
	defer target.Close()

	c := clientFor(mint, "shh")
	err := c.Query(context.Background(), target.URL, "tenant-a", "query{x}", nil, nil)
	if err == nil {
		t.Fatal("Query ignored a GraphQL errors array")
	}
}

// The mint is dialled on user-management's INTERNAL port, never the public one. The public
// port answers 404 for it (it is not served there at all), so a client that built the public
// address would fail every service-to-service call.
func TestMintDialsTheInternalPortNotThePublicOne(t *testing.T) {
	var mints int32
	internal := mintServer(t, "shh", &mints)
	defer internal.Close()
	var publicHits int32
	public := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&publicHits, 1)
		http.Error(w, "not found", http.StatusNotFound)
	}))
	defer public.Close()

	pubHost, pubPortStr, _ := net.SplitHostPort(public.Listener.Addr().String())
	pubPort, _ := strconv.Atoi(pubPortStr)
	_, intPortStr, _ := net.SplitHostPort(internal.Listener.Addr().String())
	intPort, _ := strconv.Atoi(intPortStr)

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"ok":true}}`))
	}))
	defer target.Close()

	c := New(config.UserManagementConfiguration{Hostname: pubHost, Port: uint32(pubPort), InternalPort: uint32(intPort)},
		"shh", "command-delivery", []string{string(auth.DeviceRead)})
	var out struct{ OK bool }
	if err := c.Query(context.Background(), target.URL, "acme", "{ok}", nil, &out); err != nil {
		t.Fatalf("query: %v", err)
	}
	if atomic.LoadInt32(&mints) != 1 {
		t.Fatalf("the internal listener served %d mints, want 1", mints)
	}
	if atomic.LoadInt32(&publicHits) != 0 {
		t.Fatalf("the client touched the public port %d times; the mint must go to the internal port only", publicHits)
	}
}
