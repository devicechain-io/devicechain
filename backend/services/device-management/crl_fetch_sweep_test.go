// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/x509trust/ocspclient"
	"github.com/stretchr/testify/require"
)

// Attack: a tenant names an address inside the cluster as its list's. The control is the operator
// allowing that very address.
func TestCrlFetchGoesThroughTheEgressBoundary(t *testing.T) {
	hits := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		_, _ = w.Write([]byte("list"))
	}))
	defer server.Close()
	fetch := func(allowed ...string) ocspclient.Reason {
		infra := mscfg.InfrastructureConfiguration{}
		infra.Egress.AllowedDestinations = allowed
		fetcher, err := newCrlFetcher(infra)
		require.NoError(t, err)
		_, reason := fetcher.FetchCRL(context.Background(), server.URL, 100)
		return reason
	}
	require.Equal(t, ocspclient.ReasonBlocked, fetch())
	require.Zero(t, hits)
	require.Equal(t, ocspclient.ReasonNone, fetch("127.0.0.1/32"))
	require.Equal(t, 1, hits)
}
