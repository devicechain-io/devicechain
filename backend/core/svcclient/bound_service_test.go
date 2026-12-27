// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package svcclient

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
)

const testFleetCredential = "fleet-manager-credential-0123456789abcdefghijkl"

var standingGrant = []string{string(auth.IdentitySessionStanding)}

// withFleetCredential points the credential directory at a temporary one holding the fleet manager's
// file (content "" writes no file at all).
func withFleetCredential(t *testing.T, content string) {
	t.Helper()
	dir := t.TempDir()
	prev := areaCredentialDir
	t.Cleanup(func() { areaCredentialDir = prev })
	areaCredentialDir = dir
	if content == "" {
		return
	}
	if err := os.MkdirAll(filepath.Join(dir, auth.FleetManagerCaller), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(auth.AreaMintCredentialFile(dir, auth.FleetManagerCaller), []byte(content+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The fleet manager's token: minted at the bound endpoint with its own mounted credential, never with
// the shared secret even when one was passed, with no subject in the body, and cached, so a second
// call does not mint again.
func TestFleetManagerTokenMintsAtTheBoundEndpointOnly(t *testing.T) {
	withFleetCredential(t, testFleetCredential)
	um := newRecordingUM(t, func(string) int { return http.StatusOK })
	c := New(um.cfg(), "the-shared-secret", auth.FleetManagerCaller, standingGrant)
	for i := 0; i < 2; i++ {
		tok, err := c.Token(context.Background())
		if err != nil || tok != "area-token" {
			t.Fatalf("Token = %q, %v", tok, err)
		}
	}
	got := um.requests()
	if len(got) != 1 {
		t.Fatalf("minted %d times, want once (the token is cached)", len(got))
	}
	r := got[0]
	if r.Path != auth.AreaServiceTokenPath || r.Secret != "" || r.Credential != testFleetCredential {
		t.Fatalf("mint request path=%s secret-sent=%t credential-matches=%t", r.Path, r.Secret != "", r.Credential == testFleetCredential)
	}
	if _, named := r.Body["subject"]; named {
		t.Fatalf("the body names a subject: %v", r.Body)
	}
	if a, _ := r.Body["authorities"].([]any); len(a) != 1 || a[0] != string(auth.IdentitySessionStanding) {
		t.Fatalf("authorities = %v", r.Body["authorities"])
	}
}

// Against a user-management that does not serve the fleet manager (a previous release, or one with no
// credential mounted for it) there is no token and no second try at the shared-secret endpoint.
func TestFleetManagerTokenHasNoFallback(t *testing.T) {
	for _, status := range []int{http.StatusNotFound, http.StatusUnauthorized, http.StatusServiceUnavailable} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			withFleetCredential(t, testFleetCredential)
			um := newRecordingUM(t, func(path string) int {
				if path == auth.ServiceTokenPath {
					return http.StatusOK
				}
				return status
			})
			c := New(um.cfg(), "the-shared-secret", auth.FleetManagerCaller, standingGrant)
			for i := 0; i < 2; i++ {
				if tok, err := c.Token(context.Background()); err == nil || tok != "" {
					t.Fatalf("Token = %q, %v; want no token", tok, err)
				}
			}
			for _, r := range um.requests() {
				if r.Path != auth.AreaServiceTokenPath || r.Secret != "" {
					t.Fatalf("the fleet manager's client fell back: %+v", r)
				}
			}
		})
	}
}

// With no credential mounted the client never contacts user-management at all.
func TestFleetManagerTokenWithoutACredentialFailsClosed(t *testing.T) {
	withFleetCredential(t, "")
	um := newRecordingUM(t, func(string) int { return http.StatusOK })
	c := New(um.cfg(), "the-shared-secret", auth.FleetManagerCaller, standingGrant)
	if tok, err := c.Token(context.Background()); err == nil || tok != "" {
		t.Fatalf("Token = %q, %v; want an error", tok, err)
	}
	if got := um.requests(); len(got) != 0 {
		t.Fatalf("user-management was contacted: %+v", got)
	}
}

// Token is for a bound service caller alone. A peer service, an area-bound area and a misspelling of
// the fleet manager get no token and send nothing.
func TestTokenIsRefusedToEveryOtherCaller(t *testing.T) {
	withFleetCredential(t, testFleetCredential)
	for _, subject := range []string{"device-management", "automation", "Fleet-Manager", " fleet-manager", ""} {
		t.Run(subject, func(t *testing.T) {
			um := newRecordingUM(t, func(string) int { return http.StatusOK })
			c := New(um.cfg(), "the-shared-secret", subject, standingGrant)
			tok, err := c.Token(context.Background())
			if !errors.Is(err, ErrNotATokenSource) || tok != "" {
				t.Fatalf("Token = %q, %v; want ErrNotATokenSource", tok, err)
			}
			if got := um.requests(); len(got) != 0 {
				t.Fatalf("user-management was contacted: %+v", got)
			}
		})
	}
}

// A misspelled fleet-manager subject is neither shape: it never mints, through either endpoint.
func TestFleetManagerNearMissNeverMints(t *testing.T) {
	withFleetCredential(t, testFleetCredential)
	um := newRecordingUM(t, func(string) int { return http.StatusOK })
	c := New(um.cfg(), "the-shared-secret", "Fleet-Manager", standingGrant)
	if c.secret != "" || c.credentialFile != "" || strings.HasSuffix(c.mintURL, auth.ServiceTokenPath) {
		t.Fatalf("a near-miss client can mint: secret=%t credentialFile=%q url=%s", c.secret != "", c.credentialFile, c.mintURL)
	}
	err := c.Query(context.Background(), okTarget(t).URL, "tenant-a", "query{x}", nil, nil)
	if err == nil || !strings.Contains(err.Error(), `is not the bound service caller "fleet-manager"`) {
		t.Fatalf("Query err = %v, want the near-miss refusal", err)
	}
	if got := um.requests(); len(got) != 0 {
		t.Fatalf("user-management was contacted: %+v", got)
	}
}

// The fleet manager has no tenant plane: Query refuses before it mints or sends anything.
func TestFleetManagerQueryIsRefused(t *testing.T) {
	withFleetCredential(t, testFleetCredential)
	um := newRecordingUM(t, func(string) int { return http.StatusOK })
	target := newCountingTarget(t)
	c := New(um.cfg(), "", auth.FleetManagerCaller, standingGrant)
	for _, query := range []func() error{
		func() error { return c.Query(context.Background(), target.srv.URL, "tenant-a", "query{x}", nil, nil) },
		func() error {
			return c.QueryOnBehalfOfScopedCaller(context.Background(), target.srv.URL, "tenant-a", "query{x}", nil, nil)
		},
	} {
		if err := query(); !errors.Is(err, ErrNoTenantPlane) {
			t.Fatalf("Query err = %v, want ErrNoTenantPlane", err)
		}
	}
	if got := um.requests(); len(got) != 0 {
		t.Fatalf("user-management was contacted: %+v", got)
	}
	if n := target.count(); n != 0 {
		t.Fatalf("the target was called %d times", n)
	}
	// The control: the same client is handed its token.
	if _, err := c.Token(context.Background()); err != nil {
		t.Fatalf("Token: %v", err)
	}
	if got := um.requests(); !slices.ContainsFunc(got, func(r mintRecord) bool { return r.Path == auth.AreaServiceTokenPath }) {
		t.Fatalf("the control minted nothing: %+v", got)
	}
}

type countingTarget struct {
	srv *httptest.Server
	n   atomic.Int64
}

func newCountingTarget(t *testing.T) *countingTarget {
	t.Helper()
	c := &countingTarget{}
	c.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.n.Add(1)
		_, _ = w.Write([]byte(`{"data":{}}`))
	}))
	t.Cleanup(c.srv.Close)
	return c
}

func (c *countingTarget) count() int64 { return c.n.Load() }

// The board-report caller does have a tenant plane: user-management's report operations. It reaches
// them with its own credential, asks for report:token alone and names the tenant.
func TestBoardReportCallerQueriesATenant(t *testing.T) {
	dir := t.TempDir()
	prev := areaCredentialDir
	t.Cleanup(func() { areaCredentialDir = prev })
	areaCredentialDir = dir
	const credential = "board-report-credential-0123456789abcdefghijkl"
	if err := os.MkdirAll(filepath.Join(dir, auth.BoardReportCaller), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(auth.AreaMintCredentialFile(dir, auth.BoardReportCaller), []byte(credential), 0o600); err != nil {
		t.Fatal(err)
	}
	um := newRecordingUM(t, func(string) int { return http.StatusOK })
	target := newCountingTarget(t)
	if err := NewBoardReportSeam(um.cfg()).Client.Query(context.Background(), target.srv.URL, "tenant-a", "query{x}", nil, nil); err != nil {
		t.Fatalf("Query: %v", err)
	}
	if target.count() != 1 {
		t.Fatalf("the target was called %d times, want once", target.count())
	}
	got := um.requests()
	if len(got) != 1 || got[0].Path != auth.AreaServiceTokenPath || got[0].Secret != "" || got[0].Credential != credential {
		t.Fatalf("minted %d times, or not at the bound endpoint with its own credential alone", len(got))
	}
}
