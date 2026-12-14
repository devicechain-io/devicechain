// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-sources/mqtt5frontend"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/governance"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/stretchr/testify/require"
)

// Only a definite answer may drop a queued record: user-management says the tenant has
// no active incarnation, or a LATER one than the record's. Everything else is retried.
func TestCheckHandoffIncarnation(t *testing.T) {
	recorded := time.Date(2026, 12, 1, 0, 0, 0, 123, time.UTC)
	down := errors.New("user-management unreachable")
	for name, c := range map[string]struct {
		current time.Time
		err     error
		stale   bool
		ok      bool
	}{
		"same incarnation":         {current: recorded, ok: true},
		"tenant gone":              {err: governance.ErrNoTenantIncarnation, stale: true},
		"tenant recreated":         {current: recorded.Add(time.Nanosecond), stale: true},
		"lookup failed":            {err: down},
		"current earlier":          {current: recorded.Add(-time.Nanosecond)},
		"incomplete, zero current": {current: time.Time{}},
	} {
		t.Run(name, func(t *testing.T) {
			err := checkHandoffIncarnation(recorded, c.current, c.err)
			if c.ok {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			require.Equal(t, c.stale, errors.Is(err, frontend.ErrStaleTenantIncarnation))
		})
	}
}

// The callback the worker is actually given, against a user-management that answers over
// GraphQL: what it reports stale is exactly what handoffQoS1 acknowledges unpublished.
func TestHandoffIncarnationCheckSettlesOnlyDefiniteAnswers(t *testing.T) {
	recorded := time.Date(2026, 12, 1, 0, 0, 0, 123456000, time.UTC)
	check := func(t *testing.T, response string) error {
		t.Helper()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == auth.ServiceTokenPath {
				_ = json.NewEncoder(w).Encode(auth.ServiceTokenResponse{Token: "service", ExpiresAt: 1 << 40})
				return
			}
			if response == "" {
				panic(http.ErrAbortHandler) // drop the connection: user-management unreachable
			}
			_, _ = io.WriteString(w, response)
		}))
		defer srv.Close()
		addr := srv.Listener.Addr().(*net.TCPAddr)
		cfg := config.UserManagementConfiguration{Hostname: addr.IP.String(), InternalPort: uint32(addr.Port)}
		client := svcclient.New(cfg, "secret", "event-sources", []string{"tenant:read"})
		return handoffIncarnationCheck(svcclient.Seam{Client: client, URL: srv.URL})(t.Context(), "acme", recorded)
	}
	for name, c := range map[string]struct {
		response string
		stale    bool
		ok       bool
	}{
		"current":            {response: `{"data":{"tenantGovernance":{"purgeState":"active","incarnation":"2026-12-01T00:00:00.123456Z"}}}`, ok: true},
		"tenant deleted":     {response: `{"errors":[{"message":"gone","extensions":{"code":"UNKNOWN_TENANT"}}]}`, stale: true},
		"purging":            {response: `{"data":{"tenantGovernance":{"purgeState":"purging","incarnation":"2026-12-01T00:00:00.123456Z"}}}`, stale: true},
		"recreated":          {response: `{"data":{"tenantGovernance":{"purgeState":"active","incarnation":"2026-12-02T00:00:00Z"}}}`, stale: true},
		"older peer":         {response: `{"errors":[{"message":"Cannot query field \"incarnation\" on type \"TenantGovernance\"."}]}`},
		"unreachable":        {response: ""},
		"incomplete":         {response: `{"data":{"tenantGovernance":{"purgeState":"active"}}}`},
		"unrecognized state": {response: `{"data":{"tenantGovernance":{"purgeState":"suspended","incarnation":"2026-12-01T00:00:00Z"}}}`},
	} {
		t.Run(name, func(t *testing.T) {
			err := check(t, c.response)
			if c.ok {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			require.Equal(t, c.stale, errors.Is(err, frontend.ErrStaleTenantIncarnation), "%v", err)
		})
	}
}
