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

	"github.com/devicechain-io/dc-device-management/config"
	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/sharelink"
	"github.com/stretchr/testify/require"
)

// The ownership reader is served on the share listener's mux only: the public mux, which an
// ingress routes to, does not know the path at all.
func TestShareEligibilityIsOnlyOnTheShareListener(t *testing.T) {
	prevMS, prevAPI, prevCfg := Microservice, Api, Configuration
	t.Cleanup(func() { Microservice, Api, Configuration = prevMS, prevAPI, prevCfg })
	Microservice = &core.Microservice{Readiness: core.NewReadinessGate()}
	Api = &model.Api{}
	Configuration = &config.DeviceManagementConfiguration{MaxEventFutureSkewSeconds: 300}
	req := httptest.NewRequest(http.MethodPost, sharelink.EligibilityPath, nil)
	_, pattern := Microservice.Mux().Handler(req)
	require.Empty(t, pattern, "the public mux serves the share reader")
	res := httptest.NewRecorder()
	shareReaderMux().ServeHTTP(res, req)
	require.Equal(t, http.StatusUnauthorized, res.Code, "the share listener answered without a credential")
}

func TestShareEligibilityListenerUsesPort8082AndRequiresShareLinkRead(t *testing.T) {
	require.EqualValues(t, 8082, shareReaderPort)
	prevMS, prevAPI, prevCfg := Microservice, Api, Configuration
	t.Cleanup(func() { Microservice, Api, Configuration = prevMS, prevAPI, prevCfg })
	Microservice = &core.Microservice{Readiness: core.NewReadinessGate()}
	Api = &model.Api{}
	Configuration = &config.DeviceManagementConfiguration{MaxEventFutureSkewSeconds: 300}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	require.True(t, Microservice.Readiness.MarkReady(auth.NewValidator(&key.PublicKey)))
	issuer := auth.NewIssuer(key, "test", time.Minute, time.Hour)
	mux := shareReaderMux()
	for _, tc := range []struct {
		authority auth.Authority
		status    int
	}{
		// A malformed body stops an authorized request before reaching the model.
		{auth.ShareLinkRead, http.StatusBadRequest},
		{auth.MemberVerify, http.StatusForbidden},
	} {
		t.Run(string(tc.authority), func(t *testing.T) {
			token, err := issuer.IssueService(sharelink.Subject, []string{string(tc.authority)}, "jti")
			require.NoError(t, err)
			req := httptest.NewRequest(http.MethodPost, sharelink.EligibilityPath, strings.NewReader("{}"))
			req.Header.Set("Authorization", "Bearer "+token.Token)
			req.Header.Set(auth.ServiceTenantHeader, "tenant-a")
			res := httptest.NewRecorder()
			mux.ServeHTTP(res, req)
			require.Equal(t, tc.status, res.Code)
		})
	}
}
