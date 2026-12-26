// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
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
	"github.com/stretchr/testify/require"
)

func TestBoardReportRoutesAreInternalAndAnswerOneCaller(t *testing.T) {
	ms := newUserManagementForRoutes(t, "")
	ms.Readiness = core.NewReadinessGate()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	require.True(t, ms.Readiness.MarkReady(auth.NewValidator(&key.PublicKey)))
	issuer := auth.NewIssuer(key, "test", time.Minute, time.Hour)
	registerBoardReportHandlers()

	service := func(subject string, authority auth.Authority) string {
		token, err := issuer.IssueService(subject, []string{string(authority)}, "jti")
		require.NoError(t, err)
		return token.Token
	}
	member, err := issuer.IssueAccess("tenant-a", boardreport.Subject, nil, []string{string(auth.ReportToken)}, "jti")
	require.NoError(t, err)
	for name, tc := range map[string]struct {
		token  string
		status int
	}{
		// A deliberately invalid body lets the admitted request reach validation without
		// invoking the identity store.
		"notification-management": {service(boardreport.Subject, auth.ReportToken), http.StatusBadRequest},
		"another authority":       {service(boardreport.Subject, auth.TenantRead), http.StatusForbidden},
		"a wildcard":              {service(boardreport.Subject, auth.AuthorityAll), http.StatusForbidden},
		"another service":         {service("dashboard-management", auth.ReportToken), http.StatusForbidden},
		"a member's token":        {member.Token, http.StatusUnauthorized},
		"no token":                {"", http.StatusUnauthorized},
	} {
		for _, path := range []string{boardreport.CreatePath, boardreport.TokenPath, boardreport.RevokePath} {
			t.Run(name+path, func(t *testing.T) {
				req := httptest.NewRequest(http.MethodPost, path, strings.NewReader("{}"))
				if tc.token != "" {
					req.Header.Set("Authorization", "Bearer "+tc.token)
				}
				req.Header.Set(auth.ServiceTenantHeader, "tenant-a")
				public := httptest.NewRecorder()
				ms.Mux().ServeHTTP(public, req)
				require.Equal(t, http.StatusNotFound, public.Code)
				internal := httptest.NewRecorder()
				internalAuthMux().ServeHTTP(internal, req)
				require.Equal(t, tc.status, internal.Code)
			})
		}
	}
}

// A presented owner token that does not verify is refused before any store is read. The body
// here is the exact wire notification-management will send.
func TestBoardReportCreateRefusesAnUnverifiedOwnerToken(t *testing.T) {
	ms := newUserManagementForRoutes(t, "")
	ms.Readiness = core.NewReadinessGate()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	require.True(t, ms.Readiness.MarkReady(auth.NewValidator(&key.PublicKey)))
	issuer := auth.NewIssuer(key, "test", time.Minute, time.Hour)
	registerBoardReportHandlers()
	service, err := issuer.IssueService(boardreport.Subject, []string{string(auth.ReportToken)}, "jti")
	require.NoError(t, err)

	body := `{"query":"` + boardreport.CreateDocument + `","variables":{"input":{"ownerToken":"` + service.Token + `"}}}`
	req := httptest.NewRequest(http.MethodPost, boardreport.CreatePath, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+service.Token)
	req.Header.Set(auth.ServiceTenantHeader, "tenant-a")
	w := httptest.NewRecorder()
	internalAuthMux().ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.JSONEq(t, `{"data":{"permission":{"refusal":"NOT_A_PERSON_SESSION"}}}`, w.Body.String())
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
}
