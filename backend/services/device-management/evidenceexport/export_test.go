// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package evidenceexport

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/bulkevidence"
	"github.com/devicechain-io/dc-microservice/core"
)

type testSource struct {
	calls    int
	writeErr error
}

func (*testSource) PrincipalStanding(ctx context.Context, principals, _ []string) (map[string]bool, error) {
	claims, _ := auth.ClaimsFromContext(ctx)
	return map[string]bool{principals[0]: !claims.ActingAsSuperuser}, nil
}

func (s *testSource) FleetEvidenceStatus(ctx context.Context, token string) (string, error) {
	s.calls++
	tenant, _ := core.TenantFromContext(ctx)
	if tenant != "acme" || token != "change" {
		return "", nil
	}
	return "OPEN", nil
}

func (s *testSource) WriteFleetEvidenceBody(_ context.Context, _, _ string, w io.Writer) (bulkevidence.BodySummary, error) {
	_, err := io.WriteString(w, "staged")
	return bulkevidence.BodySummary{}, errors.Join(s.writeErr, err)
}

type testKeys struct {
	calls int
	err   error
}

func (k *testKeys) Issuer(context.Context) (string, error) {
	k.calls++
	return "issuer", nil
}

func (k *testKeys) TrustBundle(context.Context) ([]byte, error) {
	k.calls++
	return []byte("public trust"), nil
}

func (k *testKeys) Sign(context.Context, bulkevidence.BodySummary) ([]byte, error) {
	k.calls++
	return []byte("trailer"), k.err
}

func TestBothEvidenceSurfacesRequireWholeTenantHumanGrant(t *testing.T) {
	for name, alter := range map[string]func(*auth.Claims){
		"missing export":        func(c *auth.Claims) { c.Authorities = []string{"device:read"} },
		"missing device read":   func(c *auth.Claims) { c.Authorities = []string{"fleet:export-evidence"} },
		"service":               func(c *auth.Claims) { c.TokenType = auth.TokenTypeService },
		"service account":       func(c *auth.Claims) { c.Subject = auth.ServiceAccountSubject("ci") },
		"agent":                 func(c *auth.Claims) { c.ClientId = "agent" },
		"scoped":                func(c *auth.Claims) { c.ScopeAnchors = []string{"group:floor"} },
		"nonmember break glass": func(c *auth.Claims) { c.ActingAsSuperuser = true },
	} {
		t.Run(name, func(t *testing.T) {
			claims := evidenceClaims()
			alter(claims)
			source, keys := &testSource{}, &testKeys{}
			service := New(source, keys, func(context.Context, string) bool { return true }, source)
			if _, err := service.Metadata(evidenceContext(claims), "change"); err == nil {
				t.Fatal("metadata accepted caller")
			}
			w := request(service, claims, DownloadPath+"?token=change")
			if w.Code != http.StatusForbidden || source.calls != 0 || keys.calls != 0 {
				t.Fatalf("refusal touched evidence or signer: %d, reads=%d, keys=%d", w.Code, source.calls, keys.calls)
			}
		})
	}
}

func TestDownloadStagesBeforeServingAndRechecksLifecycle(t *testing.T) {
	claims := evidenceClaims()
	for _, tc := range []struct {
		name            string
		token           string
		lifecycleChecks int
		writeErr        error
		signErr         error
		want            int
		keyCalls        int
	}{
		{"unknown tenant-local token", "missing", 3, nil, nil, 404, 0},
		{"initial lifecycle unavailable", "change", 0, nil, nil, 503, 0},
		{"lifecycle before signing", "change", 1, nil, nil, 503, 1},
		{"lifecycle before serving", "change", 2, nil, nil, 503, 2},
		{"truncated projection", "change", 3, model.ErrFleetEvidenceTooLarge, nil, 413, 1},
		{"signer unavailable", "change", 3, nil, errors.New("failed"), 503, 2},
		{"completed", "change", 3, nil, nil, 200, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source, keys := &testSource{writeErr: tc.writeErr}, &testKeys{err: tc.signErr}
			checks := 0
			service := New(source, keys, func(context.Context, string) bool {
				checks++
				return checks <= tc.lifecycleChecks
			}, source)
			w := request(service, claims, DownloadPath+"?token="+tc.token)
			if w.Code != tc.want || keys.calls != tc.keyCalls {
				t.Fatalf("status %d, keys=%d, body=%q", w.Code, keys.calls, w.Body)
			}
			if tc.want == http.StatusOK {
				if w.Body.String() != "stagedtrailer" || w.Header().Get("Content-Length") != "13" ||
					w.Header().Get("Cache-Control") != "private, no-store" {
					t.Fatalf("bad completed response: %v %q", w.Header(), w.Body)
				}
			} else if w.Header().Get("Content-Disposition") != "" {
				t.Fatal("failure advertised an attachment")
			}
			if !service.admit(claims.Tenant) {
				t.Fatal("download did not release its staging slot")
			}
			service.release(claims.Tenant)
		})
	}
}

func TestMetadataAndTrustWithoutIssuingEvidence(t *testing.T) {
	claims := evidenceClaims()
	source, keys := &testSource{}, &testKeys{}
	service := New(source, keys, func(context.Context, string) bool { return true }, source)
	meta, err := service.Metadata(evidenceContext(claims), "change")
	if err != nil || meta == nil || meta.EvidenceState != "OPEN" || meta.Code != nil || meta.DownloadRoute == nil ||
		*meta.DownloadRoute != "/api/device-management/bulk-change-evidence?token=change" || keys.calls != 0 {
		t.Fatalf("metadata = %+v, %v, key calls = %d", meta, err, keys.calls)
	}
	w := request(service, claims, TrustPath)
	if w.Code != http.StatusOK || w.Body.String() != "public trust" || w.Header().Get("Content-Type") != "application/json" || keys.calls != 1 {
		t.Fatalf("trust response = %d %q, key calls = %d", w.Code, w.Body, keys.calls)
	}
}

func TestExportConcurrencyShares(t *testing.T) {
	service := New(nil, nil, nil, nil)
	if !service.admit("first") || service.admit("first") || !service.admit("other") || service.admit("extra") {
		t.Fatal("unexpected admission at replica or tenant limit")
	}
	service.release("first")
	if !service.admit("extra") {
		t.Fatal("released slot is unavailable")
	}
}

func evidenceClaims() *auth.Claims {
	return &auth.Claims{Tenant: "acme", Username: "auditor", TokenType: auth.TokenTypeAccess,
		Authorities: []string{"device:read", "fleet:export-evidence"}}
}

func evidenceContext(claims *auth.Claims) context.Context {
	return core.WithTenant(auth.WithClaims(context.Background(), claims), claims.Tenant)
}

func request(s *Service, claims *auth.Claims, path string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, path, nil)
	r.Header.Set("Authorization", "Bearer fixture")
	s.Handler(auth.BearerAuth{Verify: func(string, func(string) string) (*auth.Claims, string, error) {
		return claims, claims.Tenant, nil
	}}).ServeHTTP(w, r)
	return w
}
