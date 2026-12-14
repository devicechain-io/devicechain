// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package governance

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/stretchr/testify/require"
)

func fleetResolverForTest(t *testing.T, response func(string) string) *FleetCeilingResolver {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == auth.ServiceTokenPath {
			_ = json.NewEncoder(w).Encode(auth.ServiceTokenResponse{Token: "service", ExpiresAt: 1 << 40})
			return
		}
		var q struct{ Query string }
		const want = "query { tenantGovernance { fleetTargetsPerOperation fleetUnpostedLines " +
			"fleetEvidenceOpenLines fleetRetainedLines fleetAttemptsPerSecond } }"
		if json.NewDecoder(r.Body).Decode(&q) != nil || q.Query != want {
			t.Errorf("unexpected fleet query %q", q.Query)
			http.Error(w, "invalid request", http.StatusBadRequest)
			return
		}
		body := response(r.Header.Get(auth.ServiceTenantHeader))
		if body == "" {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	addr := srv.Listener.Addr().(*net.TCPAddr)
	client := svcclient.New(config.UserManagementConfiguration{Hostname: addr.IP.String(), InternalPort: uint32(addr.Port)},
		"secret", "device-management", []string{string(auth.TenantRead)})
	return NewFleetCeilingResolver(client, srv.URL)
}

func TestFleetCeilingTenantIsolationAndInheritance(t *testing.T) {
	var reduced atomic.Bool
	r := fleetResolverForTest(t, func(tenant string) string {
		switch tenant {
		case "entitled":
			if reduced.Load() {
				return `{"data":{"tenantGovernance":{"fleetTargetsPerOperation":17,"fleetUnpostedLines":null,
					"fleetEvidenceOpenLines":null,"fleetRetainedLines":null,"fleetAttemptsPerSecond":null}}}`
			}
			return `{"data":{"tenantGovernance":{"fleetTargetsPerOperation":100000,"fleetUnpostedLines":100000,
				"fleetEvidenceOpenLines":100000,"fleetRetainedLines":500000,"fleetAttemptsPerSecond":400}}}`
		case "small":
			return `{"data":{"tenantGovernance":{"fleetTargetsPerOperation":1,"fleetUnpostedLines":2,
				"fleetEvidenceOpenLines":3,"fleetRetainedLines":4,"fleetAttemptsPerSecond":5}}}`
		case "legacy":
			return `{"data":{"tenantGovernance":{"fleetTargetsPerOperation":null,"fleetUnpostedLines":null,
				"fleetEvidenceOpenLines":null,"fleetRetainedLines":null,"fleetAttemptsPerSecond":null}}}`
		default:
			return `{"data":{"tenantGovernance":{"fleetTargetsPerOperation":1}}}`
		}
	})
	read := func(tenant string, want FleetCeilings) {
		t.Helper()
		got, err := r.Resolve(core.WithTenant(t.Context(), tenant), tenant)
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
	read("entitled", FleetCeilings{100_000, 100_000, 100_000, 500_000, 400})
	read("legacy", FleetCeilings{10_000, 20_000, 100_000, 500_000, 50})
	read("small", FleetCeilings{1, 2, 3, 4, 5})
	reduced.Store(true)
	read("entitled", FleetCeilings{17, 20_000, 100_000, 500_000, 50})
	_, err := r.Resolve(core.WithTenant(t.Context(), "legacy"), "entitled")
	require.Error(t, err)
}

func TestFleetCeilingRejectsInvalidTenantBeforeLookup(t *testing.T) {
	var calls atomic.Int32
	r := fleetResolverForTest(t, func(string) string {
		calls.Add(1)
		return ""
	})
	for _, tenant := range []string{"", " ", " entitled", "entitled "} {
		got, err := r.Resolve(t.Context(), tenant)
		require.Error(t, err)
		require.Zero(t, got)
	}
	require.Zero(t, calls.Load())
}

func TestFleetCeilingRefusesFailedOrInvalidReads(t *testing.T) {
	var reply atomic.Value
	r := fleetResolverForTest(t, func(string) string { return reply.Load().(string) })
	deny := func(body string) {
		t.Helper()
		reply.Store(body)
		got, err := r.Resolve(t.Context(), "tenant")
		require.Error(t, err, "%s", body)
		require.Zero(t, got, "%s", body)
	}
	deny("")
	deny(`{"errors":[{"message":"Cannot query field fleetTargetsPerOperation on type TenantGovernance."}]}`)
	deny(`{"data":{"tenantGovernance":{"fleetAttemptsPerSecond":400}},"errors":[{"message":"partial"}]}`)
	deny(`{"data":{"tenantGovernance":null}}`)
	deny(`{"data":{}}`)
	deny(`{"data":{"tenantGovernance":{}}}`)
	maxima := map[string]int{
		"fleetTargetsPerOperation": 100000, "fleetUnpostedLines": 100000, "fleetEvidenceOpenLines": 100000,
		"fleetRetainedLines": 500000, "fleetAttemptsPerSecond": 400,
	}
	require.Equal(t, maxima, FleetCeilingMaxima())
	fields := make(map[string]any)
	for key := range maxima {
		fields[key] = nil
	}
	denyFields := func() {
		t.Helper()
		body, err := json.Marshal(fields)
		require.NoError(t, err)
		deny(fmt.Sprintf(`{"data":{"tenantGovernance":%s}}`, body))
	}
	for key, max := range maxima {
		delete(fields, key)
		denyFields()
		for _, bad := range []any{0, -1, 1.5, true, "1", max + 1} {
			fields[key] = bad
			denyFields()
		}
		fields[key] = nil
	}
	require.LessOrEqual(t, maxima[FleetUnpostedLinesField], ledger.InstanceUnpostedLines)
	require.LessOrEqual(t, maxima[FleetEvidenceOpenLinesField], ledger.InstanceEvidenceOpenLines)
	require.LessOrEqual(t, maxima[FleetRetainedLinesField], ledger.InstanceRetainedLines)
	require.LessOrEqual(t, maxima[FleetAttemptsPerSecondField], ledger.InstancePostsPerSecond)
}
