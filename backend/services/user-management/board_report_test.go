// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/boardreport"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// recordedReports answers each operation and records that it was reached, and for which tenant.
type recordedReports struct{ calls []string }

func (r *recordedReports) CreateReportPermission(_ context.Context, tenant string, owner *auth.Claims) (boardreport.Permission, error) {
	r.calls = append(r.calls, "create "+tenant+" "+owner.Username)
	return boardreport.Permission{ID: "made"}, nil
}

func (r *recordedReports) IssueReportToken(_ context.Context, tenant, permission string, recipients []string) (boardreport.Token, error) {
	r.calls = append(r.calls, "token "+tenant+" "+permission)
	return boardreport.Token{Token: "issued", Recipients: recipients}, nil
}

func (r *recordedReports) RevokeReportPermission(_ context.Context, tenant, permission string) (boardreport.Revoked, error) {
	r.calls = append(r.calls, "revoke "+tenant+" "+permission)
	return boardreport.Revoked{Revoked: true}, nil
}

type boardReportFixture struct {
	ms      *core.Microservice
	issuer  *auth.Issuer
	reports *recordedReports
}

func newBoardReportFixture(t *testing.T, tenants string) *boardReportFixture {
	t.Helper()
	f := &boardReportFixture{ms: newUserManagementForRoutes(t, ""), reports: &recordedReports{}}
	f.ms.Readiness = core.NewReadinessGate()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	require.True(t, f.ms.Readiness.MarkReady(auth.NewValidator(&key.PublicKey)))
	f.issuer = auth.NewIssuer(key, "test", time.Minute, time.Hour)
	require.NoError(t, registerBoardReportHandlers(tenants, f.reports))
	return f
}

func (f *boardReportFixture) service(t *testing.T, subject string, authority auth.Authority) string {
	t.Helper()
	token, err := f.issuer.IssueService(subject, []string{string(authority)}, "jti")
	require.NoError(t, err)
	return token.Token
}

func (f *boardReportFixture) post(mux http.Handler, path, bearer, tenant, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	req.Header.Set(auth.ServiceTenantHeader, tenant)
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, req)
	return w
}

var boardReportPaths = []string{boardreport.CreatePath, boardreport.TokenPath, boardreport.RevokePath}

// boardReportCalls is one well-formed request per operation: the exact wire the caller will send.
func (f *boardReportFixture) calls(t *testing.T, id string) map[string]string {
	t.Helper()
	owner, err := f.issuer.IssueAccess("tenant-a", "ana@example.com", nil, nil, "jti")
	require.NoError(t, err)
	byID := `","variables":{"input":{"id":"` + id + `"}}}`
	forRecipient := `","variables":{"input":{"id":"` + id + `","recipients":["ben@example.com"]}}}`
	return map[string]string{
		boardreport.CreatePath: `{"query":"` + boardreport.CreateDocument + `","variables":{"input":{"ownerToken":"` + owner.Token + `"}}}`,
		boardreport.TokenPath:  `{"query":"` + boardreport.TokenDocument + forRecipient,
		boardreport.RevokePath: `{"query":"` + boardreport.RevokeDocument + byID,
	}
}

func TestBoardReportRoutesAreInternalAndAnswerOneCaller(t *testing.T) {
	f := newBoardReportFixture(t, "tenant-a")
	member, err := f.issuer.IssueAccess("tenant-a", boardreport.Subject, nil, []string{string(auth.ReportToken)}, "jti")
	require.NoError(t, err)
	for name, tc := range map[string]struct {
		token  string
		status int
	}{
		// A deliberately invalid body lets the admitted request reach validation and stop there.
		"the board-report caller": {f.service(t, boardreport.Subject, auth.ReportToken), http.StatusBadRequest},
		"another authority":       {f.service(t, boardreport.Subject, auth.TenantRead), http.StatusForbidden},
		"a wildcard":              {f.service(t, boardreport.Subject, auth.AuthorityAll), http.StatusForbidden},
		"notification-management": {f.service(t, "notification-management", auth.ReportToken), http.StatusForbidden},
		"another service":         {f.service(t, "dashboard-management", auth.ReportToken), http.StatusForbidden},
		"a member's token":        {member.Token, http.StatusUnauthorized},
		"no token":                {"", http.StatusUnauthorized},
	} {
		for _, path := range boardReportPaths {
			t.Run(name+path, func(t *testing.T) {
				require.Equal(t, http.StatusNotFound, f.post(f.ms.Mux(), path, tc.token, "tenant-a", "{}").Code)
				require.Equal(t, tc.status, f.post(internalAuthMux(), path, tc.token, "tenant-a", "{}").Code)
			})
		}
	}
	require.Empty(t, f.reports.calls)
}

// Off is the default: the same well-formed requests that work below find no route.
func TestBoardReportsAreOffUnlessTenantsAreNamed(t *testing.T) {
	for _, off := range []string{"", "  "} {
		f := newBoardReportFixture(t, off)
		for path, body := range f.calls(t, uuid.NewString()) {
			w := f.post(internalAuthMux(), path, f.service(t, boardreport.Subject, auth.ReportToken), "tenant-a", body)
			require.Equal(t, http.StatusNotFound, w.Code, path)
		}
		require.Empty(t, f.reports.calls)
	}
	newUserManagementForRoutes(t, "")
	require.ErrorContains(t, registerBoardReportHandlers("tenant-a;tenant-b", &recordedReports{}), boardreport.TenantsEnv)
}

// Create and token refuse a tenant the operator did not name, before anything is read, and serve
// one that is named. Revoke serves both.
func TestBoardReportsAnswerOnlyTheNamedTenants(t *testing.T) {
	f := newBoardReportFixture(t, "tenant-b, tenant-a")
	id := uuid.NewString()
	caller := f.service(t, boardreport.Subject, auth.ReportToken)
	want := map[string]struct{ refused, served, call string }{
		boardreport.CreatePath: {`{"data":{"permission":{"refusal":"NOT_ENABLED"}}}`, `{"data":{"permission":{"id":"made"}}}`, "create tenant-a ana@example.com"},
		boardreport.TokenPath:  {`{"data":{"token":{"refusal":"NOT_ENABLED"}}}`, `{"data":{"token":{"token":"issued","recipients":["ben@example.com"]}}}`, "token tenant-a " + id},
		boardreport.RevokePath: {"", `{"data":{"revoked":{"revoked":true}}}`, "revoke tenant-a " + id},
	}
	for path, body := range f.calls(t, id) {
		t.Run(path, func(t *testing.T) {
			f.reports.calls = nil
			for _, unnamed := range []string{"tenant-c", "Tenant-A", "tenant"} {
				w := f.post(internalAuthMux(), path, caller, unnamed, body)
				require.Equal(t, http.StatusOK, w.Code)
				if path == boardreport.RevokePath {
					require.JSONEq(t, want[path].served, w.Body.String())
					require.Equal(t, []string{"revoke " + unnamed + " " + id}, f.reports.calls)
					f.reports.calls = nil
					continue
				}
				require.JSONEq(t, want[path].refused, w.Body.String())
			}
			require.Empty(t, f.reports.calls)
			w := f.post(internalAuthMux(), path, caller, "tenant-a", body)
			require.Equal(t, http.StatusOK, w.Code)
			require.JSONEq(t, want[path].served, w.Body.String())
			require.Equal(t, []string{want[path].call}, f.reports.calls)
		})
	}
}

// A presented owner token that does not verify is refused before any store is read.
func TestBoardReportCreateRefusesAnUnverifiedOwnerToken(t *testing.T) {
	f := newBoardReportFixture(t, "tenant-a")
	service := f.service(t, boardreport.Subject, auth.ReportToken)
	body := `{"query":"` + boardreport.CreateDocument + `","variables":{"input":{"ownerToken":"` + service + `"}}}`
	w := f.post(internalAuthMux(), boardreport.CreatePath, service, "tenant-a", body)
	require.Equal(t, http.StatusOK, w.Code)
	require.JSONEq(t, `{"data":{"permission":{"refusal":"NOT_A_PERSON_SESSION"}}}`, w.Body.String())
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	require.Empty(t, f.reports.calls)
}
