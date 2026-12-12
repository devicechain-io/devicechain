// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package governance

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/svcclient"
	"github.com/stretchr/testify/require"
)

func TestReadTenantIncarnation(t *testing.T) {
	read := func(t *testing.T, response string) (time.Time, error) {
		t.Helper()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == auth.ServiceTokenPath {
				_ = json.NewEncoder(w).Encode(auth.ServiceTokenResponse{Token: "service", ExpiresAt: 1 << 40})
				return
			}
			if response == "" {
				panic(http.ErrAbortHandler) // Drop the connection before sending a response.
			}
			_, _ = io.WriteString(w, response)
		}))
		defer srv.Close()
		addr := srv.Listener.Addr().(*net.TCPAddr)
		cfg := config.UserManagementConfiguration{Hostname: addr.IP.String(), InternalPort: uint32(addr.Port)}
		client := svcclient.New(cfg, "secret", "device-management", []string{"tenant:read"})
		return ReadTenantIncarnation(t.Context(), svcclient.Seam{Client: client, URL: srv.URL}, "acme")
	}

	t.Run("active", func(t *testing.T) {
		got, err := read(t, `{"data":{"tenantGovernance":{"purgeState":"active","incarnation":"2026-12-01T00:00:00.123456Z"}}}`)
		require.NoError(t, err)
		require.Equal(t, time.Date(2026, 12, 1, 0, 0, 0, 123456000, time.UTC), got)
	})
	for name, response := range map[string]string{
		"unknown tenant": `{"errors":[{"message":"gone","extensions":{"code":"UNKNOWN_TENANT"}}]}`,
		"purging":        `{"data":{"tenantGovernance":{"purgeState":"purging","incarnation":"2026-12-01T00:00:00Z"}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			got, err := read(t, response)
			require.ErrorIs(t, err, ErrNoTenantIncarnation)
			require.NotErrorIs(t, err, ErrUnrecognizedTenantLifecycle)
			require.Zero(t, got)
		})
	}
	// Not active, so still no incarnation (a door refuses it), but not a known deletion.
	for name, response := range map[string]string{
		"unrecognized state":              `{"data":{"tenantGovernance":{"purgeState":"suspended","incarnation":"2026-12-01T00:00:00Z"}}}`,
		"padded state, missing timestamp": `{"data":{"tenantGovernance":{"purgeState":"active "}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			got, err := read(t, response)
			require.ErrorIs(t, err, ErrNoTenantIncarnation)
			require.ErrorIs(t, err, ErrUnrecognizedTenantLifecycle)
			require.Zero(t, got)
		})
	}
	for name, response := range map[string]string{
		"unrelated code":    `{"errors":[{"message":"unknown tenant","extensions":{"code":"FORBIDDEN"}}]}`,
		"older peer":        `{"errors":[{"message":"Cannot query field \"incarnation\" on type \"TenantGovernance\"."}]}`,
		"transport failure": "",
		"empty response":    `{}`,
		"missing state":     `{"data":{"tenantGovernance":{"incarnation":"2026-12-01T00:00:00Z"}}}`,
		"missing timestamp": `{"data":{"tenantGovernance":{"purgeState":"active"}}}`,
		"zero timestamp":    `{"data":{"tenantGovernance":{"purgeState":"active","incarnation":"0001-01-01T00:00:00Z"}}}`,
	} {
		t.Run(name, func(t *testing.T) {
			got, err := read(t, response)
			require.Error(t, err)
			require.NotErrorIs(t, err, ErrNoTenantIncarnation)
			require.Zero(t, got)
			switch name {
			case "unrelated code", "older peer":
				var gql *svcclient.GraphQLError
				require.ErrorAs(t, err, &gql)
			case "transport failure":
				var transport *url.Error
				require.ErrorAs(t, err, &transport)
			}
		})
	}
}
