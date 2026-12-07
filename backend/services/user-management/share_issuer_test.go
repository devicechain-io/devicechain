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
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/sharelink"
	"github.com/stretchr/testify/require"
)

func TestShareIssuerRouteIsInternalAndRequiresMemberVerify(t *testing.T) {
	ms := newUserManagementForRoutes(t, "")
	ms.Readiness = core.NewReadinessGate()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	require.True(t, ms.Readiness.MarkReady(auth.NewValidator(&key.PublicKey)))
	issuer := auth.NewIssuer(key, "test", time.Minute, time.Hour)
	registerShareIssuerHandler()

	for _, tc := range []struct {
		authority auth.Authority
		status    int
	}{
		// A deliberately invalid body lets the correctly authorized request reach validation
		// without invoking the identity store.
		{auth.MemberVerify, http.StatusBadRequest},
		{auth.ShareLinkRead, http.StatusForbidden},
	} {
		t.Run(string(tc.authority), func(t *testing.T) {
			token, err := issuer.IssueService(sharelink.Subject, []string{string(tc.authority)}, "jti")
			require.NoError(t, err)
			req := httptest.NewRequest(http.MethodPost, sharelink.MemberVerifyPath, strings.NewReader("{}"))
			req.Header.Set("Authorization", "Bearer "+token.Token)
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
