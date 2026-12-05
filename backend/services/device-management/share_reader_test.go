// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/sharelink"
	"github.com/stretchr/testify/require"
)

func TestShareEligibilityIsAbsentFromPublicMux(t *testing.T) {
	prevMS, prevAPI := Microservice, Api
	prevMux, prevServer, prevTenants := shareReaderMux, shareReaderServer, shareReaderTenants
	t.Cleanup(func() {
		Microservice, Api = prevMS, prevAPI
		shareReaderMux, shareReaderServer, shareReaderTenants = prevMux, prevServer, prevTenants
	})
	Microservice = &core.Microservice{Readiness: core.NewReadinessGate()}
	Api = &model.Api{}
	t.Setenv(core.ShareLinkTenantsEnv, "acme")
	require.NoError(t, wireShareReader())
	req := httptest.NewRequest(http.MethodPost, sharelink.EligibilityPath, nil)
	_, pattern := Microservice.Mux().Handler(req)
	require.Empty(t, pattern)
	res := httptest.NewRecorder()
	shareReaderMux.ServeHTTP(res, req)
	require.Equal(t, http.StatusUnauthorized, res.Code)
}
