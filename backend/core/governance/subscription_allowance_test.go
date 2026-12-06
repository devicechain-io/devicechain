// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package governance

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/devicechain-io/dc-microservice/test"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
)

var subscriptionAllowanceLogs *test.LogSink

func TestMain(m *testing.M) {
	subscriptionAllowanceLogs = test.InstallLogSink()
	os.Exit(m.Run())
}

func TestSubscriptionAllowanceSeamFailure(t *testing.T) {
	logs := subscriptionAllowanceLogs.Capture(t)
	failures := subscriptionAllowanceFailures.WithLabelValues("seam")
	before := testutil.ToFloat64(failures)
	resolve := SubscriptionAllowanceFromSeam(svcclient.Seam{}, svcclient.MissingError{Key: "user management"})
	require.Nil(t, resolve)
	require.Equal(t, before+1, testutil.ToFloat64(failures))
	require.Contains(t, logs.String(), "Cannot configure tier subscription allowance lookup; using instance allowance")
}

func TestSubscriptionAllowanceLookupFailureAndRecovery(t *testing.T) {
	var readFails, mintFails atomic.Bool
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case auth.ServiceTokenPath:
			if mintFails.Load() {
				http.Error(w, "mint refused", http.StatusForbidden)
				return
			}
			body, err := io.ReadAll(r.Body)
			if err != nil || !strings.Contains(string(body), "tenant:read") {
				http.Error(w, "wrong grant", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(auth.ServiceTokenResponse{Token: "fixture-token", ExpiresAt: 1 << 40})
		case "/graphql":
			var q struct {
				Query string `json:"query"`
			}
			if json.NewDecoder(r.Body).Decode(&q) != nil ||
				q.Query != "query { tenantGovernance { subscriptionsPerTenant } }" ||
				r.Header.Get("Authorization") != "Bearer fixture-token" ||
				r.Header.Get(auth.ServiceTenantHeader) != "acme" {
				http.Error(w, "unexpected governance request", http.StatusBadRequest)
				return
			}
			if readFails.Load() {
				_, _ = io.WriteString(w, `{"errors":[{"message":"governance lookup unavailable"}]}`)
				return
			}
			_, _ = io.WriteString(w, `{"data":{"tenantGovernance":{"subscriptionsPerTenant":17}}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(peer.Close)
	host, portText, err := net.SplitHostPort(peer.Listener.Addr().String())
	require.NoError(t, err)
	port, err := strconv.Atoi(portText)
	require.NoError(t, err)
	infra := config.InfrastructureConfiguration{
		UserManagement: config.UserManagementConfiguration{Hostname: host, Port: uint32(port), InternalPort: uint32(port)},
	}
	infra.ServiceAuth.Secret = "fixture-secret"
	peers := svcclient.NewPeers(infra, "device-management")

	const tenant = "acme"
	t.Run("a failed refresh uses the fallback until recovery", func(t *testing.T) {
		logs := subscriptionAllowanceLogs.Capture(t)
		seam, err := peers.UserManagement(auth.TenantRead)
		require.NoError(t, err)
		resolver := newSubscriptionAllowanceResolver(seam)
		clock := newFakeClock()
		resolver.Configure(ResolverOptions{TTL: time.Minute, NegativeTTL: time.Second, Clock: clock.now})
		require.Zero(t, resolver.resolve(tenant), "a cold read uses the instance allowance")
		drain(t, resolver)
		require.Equal(t, 17, resolver.resolve(tenant))

		failures := subscriptionAllowanceFailures.WithLabelValues("read")
		before := testutil.ToFloat64(failures)
		readFails.Store(true)
		clock.advance(time.Minute)
		require.Equal(t, 17, resolver.resolve(tenant), "a refresh in flight keeps the cached ceiling")
		drain(t, resolver)
		require.Zero(t, resolver.resolve(tenant), "a failed refresh uses the instance allowance")
		require.Equal(t, before+1, testutil.ToFloat64(failures))
		require.Contains(t, logs.String(), "governance lookup unavailable")
		require.Contains(t, logs.String(), "Failed to refresh per-tenant setting; using platform default")

		readFails.Store(false)
		clock.advance(time.Second)
		require.Zero(t, resolver.resolve(tenant))
		drain(t, resolver)
		require.Equal(t, 17, resolver.resolve(tenant))
	})

	t.Run("a failed token mint is counted separately", func(t *testing.T) {
		logs := subscriptionAllowanceLogs.Capture(t)
		mintFails.Store(true)
		seam, err := peers.UserManagement(auth.TenantRead)
		require.NoError(t, err)
		resolver := newSubscriptionAllowanceResolver(seam)
		failures := subscriptionAllowanceFailures.WithLabelValues("mint")
		before := testutil.ToFloat64(failures)
		require.Zero(t, resolver.resolve(tenant))
		drain(t, resolver)
		require.Zero(t, resolver.resolve(tenant))
		require.Equal(t, before+1, testutil.ToFloat64(failures))
		require.Contains(t, logs.String(), "could not obtain a service token")
		require.Contains(t, logs.String(), "Failed to refresh per-tenant setting; using platform default")
	})
}
