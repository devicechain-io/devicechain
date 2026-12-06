// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/sharelink"
	"github.com/stretchr/testify/require"
)

// The readings reader is served on the share listener's mux only: the public mux, which an
// ingress routes to, does not know the path at all.
func TestShareReadingsAreOnlyOnTheShareListener(t *testing.T) {
	prevMS, prevAPI := Microservice, Api
	t.Cleanup(func() { Microservice, Api = prevMS, prevAPI })
	Microservice = &core.Microservice{Readiness: core.NewReadinessGate()}
	Api = &model.Api{}
	req := httptest.NewRequest(http.MethodPost, sharelink.ReadingsPath, nil)
	_, pattern := Microservice.Mux().Handler(req)
	require.Empty(t, pattern, "the public mux serves the share reader")
	res := httptest.NewRecorder()
	shareReaderMux().ServeHTTP(res, req)
	require.Equal(t, http.StatusUnauthorized, res.Code, "the share listener answered without a credential")
}
