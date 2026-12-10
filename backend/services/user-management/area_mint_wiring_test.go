// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-user-management/identity"
)

// The area-bound mint as main.go wires it: on the internal listener and not the public one, reading
// the credential from the mounted file, judging with the PRODUCTION ceiling table. None of these
// requests reaches the issuer (the routes test's Manager is a zero value), which is the point: every
// one of them must be refused before it. A request inside automation's ceiling does reach the
// issuer, so it is tested against a real one, in TestAreaMintProductionCeilingIssuesAutomationsGrant.
func TestAreaMintIsWiredOnTheInternalListenerWithTheProductionCeiling(t *testing.T) {
	ms := newUserManagementForRoutes(t, "https://iot.example.com/api/user-management")
	ms.InstanceConfiguration.Infrastructure.ServiceAuth.Secret = "right-secret"

	dir := t.TempDir()
	prevDir := areaMintCredentialDir
	t.Cleanup(func() { areaMintCredentialDir = prevDir })
	areaMintCredentialDir = dir
	const credential = "automation-credential-0123456789abcdefghijklmnopq"
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "automation"), 0o700))
	// A trailing newline, as `kubectl create secret --from-file` leaves one, still matches.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "automation", auth.AreaMintCredentialKey), []byte(credential+"\n"), 0o600))

	registerKeyHandlers()
	registerServiceTokenHandler(identity.ServiceTokenCeilingObserve)
	registerOAuthHandlersIfEnabled()
	registerSsoHandlersIfEnabled()
	registerAdminHandler()
	registerSettingsHandler()
	ms.RegisterProbes(nil)

	public := httptest.NewServer(ms.Mux())
	defer public.Close()
	internal := httptest.NewServer(internalAuthMux())
	defer internal.Close()

	post := func(t *testing.T, base, header, value, body string) int {
		req, err := http.NewRequest(http.MethodPost, base+auth.AreaServiceTokenPath, strings.NewReader(body))
		require.NoError(t, err)
		if header != "" {
			req.Header.Set(header, value)
		}
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		return resp.StatusCode
	}

	require.Equal(t, http.StatusNotFound, post(t, public.URL, auth.AreaCredentialHeader, credential, `{"authorities":["device:read"]}`),
		"the area-bound mint is on the PUBLIC mux")

	for _, tc := range []struct {
		name, header, value, body string
		want                      int
	}{
		{"device:write", auth.AreaCredentialHeader, credential, `{"authorities":["device:write"]}`, http.StatusForbidden},
		{"the super-authority", auth.AreaCredentialHeader, credential, `{"authorities":["*"]}`, http.StatusForbidden},
		{"a named subject", auth.AreaCredentialHeader, credential, `{"subject":"lwm2m-ingest","authorities":["device:read"]}`, http.StatusBadRequest},
		// Inside the ceiling on one authority is still over it on the request as a whole.
		{"tenant:read with device:write", auth.AreaCredentialHeader, credential, `{"authorities":["tenant:read","device:write"]}`, http.StatusForbidden},
		{"a wrong credential", auth.AreaCredentialHeader, credential + "x", `{"authorities":["device:read"]}`, http.StatusUnauthorized},
		{"the shared secret instead", auth.ServiceSecretHeader, "right-secret", `{"authorities":["device:read"]}`, http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, post(t, internal.URL, tc.header, tc.value, tc.body))
		})
	}

	rec := httptest.NewRecorder()
	ms.MetricsHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	require.Contains(t, body, `_area_mint_requests_total{area="automation",result="over_ceiling"} 2`)
	require.Contains(t, body, `_area_mint_requests_total{area="automation",result="issued"} 0`)
	require.Contains(t, body, `_area_mint_requests_total{area="automation",result="wildcard"} 1`)
	require.Contains(t, body, `_area_mint_requests_total{area="automation",result="invalid_request"} 1`)
	require.Contains(t, body, `_area_mint_requests_total{area="other",result="bad_credential"} 2`)
	require.NotContains(t, body, credential)
}

// With no area mount configured, stale credentials are refused as revoked.
func TestAreaMintWithNoMountedCredentialIsUnauthorized(t *testing.T) {
	newUserManagementForRoutes(t, "")
	prevDir := areaMintCredentialDir
	t.Cleanup(func() { areaMintCredentialDir = prevDir })
	areaMintCredentialDir = t.TempDir()
	registerServiceTokenHandler(identity.ServiceTokenCeilingObserve)

	internal := httptest.NewServer(internalAuthMux())
	defer internal.Close()
	req, err := http.NewRequest(http.MethodPost, internal.URL+auth.AreaServiceTokenPath, strings.NewReader(`{"authorities":["device:read"]}`))
	require.NoError(t, err)
	req.Header.Set(auth.AreaCredentialHeader, strings.Repeat("a", 64))
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, http.StatusUnauthorized, resp.StatusCode)
}

// A configured mount survives optional-Secret absence and load failures. None
// of these states may be counted as a stale credential from a disabled area.
func TestAreaMintMountedCredentialUnavailableStays503(t *testing.T) {
	for _, state := range []string{"missing file", "empty file", "short file", "unreadable file"} {
		t.Run(state, func(t *testing.T) {
			ms := newUserManagementForRoutes(t, "")
			previous := areaMintCredentialDir
			t.Cleanup(func() { areaMintCredentialDir = previous })
			areaMintCredentialDir = t.TempDir()
			dir := filepath.Join(areaMintCredentialDir, "automation")
			require.NoError(t, os.Mkdir(dir, 0o700))
			file := auth.AreaMintCredentialFile(areaMintCredentialDir, "automation")
			switch state {
			case "empty file":
				require.NoError(t, os.WriteFile(file, nil, 0o600))
			case "short file":
				require.NoError(t, os.WriteFile(file, []byte("short"), 0o600))
			case "unreadable file":
				require.NoError(t, os.Mkdir(file, 0o700))
			}
			registerServiceTokenHandler(identity.ServiceTokenCeilingObserve)
			rec := httptest.NewRecorder()
			internalAuthMux().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, auth.AreaServiceTokenPath, strings.NewReader(`{"authorities":["device:read"]}`)))
			require.Equal(t, http.StatusServiceUnavailable, rec.Code)
			metric := httptest.NewRecorder()
			ms.MetricsHandler().ServeHTTP(metric, httptest.NewRequest(http.MethodGet, "/metrics", nil))
			require.Contains(t, metric.Body.String(), `_area_mint_requests_total{area="other",result="bad_credential"} 0`)
		})
	}
}

// The fleet manager on the bound mint, as main.go wires it. A data-plane instance mounts no
// credential for it, so its credential matches nobody (401). Mounted, as only the fleet manager's own
// deployment does, the same credential is judged as the fleet manager against the production ceiling:
// a request outside it is refused as over that ceiling (403), which a mint wired to the area-bound
// list alone could never answer, since there the credential would match nobody.
func TestFleetManagerOnTheBoundMintAsWired(t *testing.T) {
	const automation = "automation-credential-0123456789abcdefghijklmnopq"
	const fleet = "fleet-manager-credential-0123456789abcdefghijkl"
	post := func(t *testing.T, credential, body string) int {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, auth.AreaServiceTokenPath, strings.NewReader(body))
		req.Header.Set(auth.AreaCredentialHeader, credential)
		internalAuthMux().ServeHTTP(rec, req)
		return rec.Code
	}
	mount := func(t *testing.T, dir, caller, credential string) {
		require.NoError(t, os.MkdirAll(filepath.Join(dir, caller), 0o700))
		require.NoError(t, os.WriteFile(auth.AreaMintCredentialFile(dir, caller), []byte(credential+"\n"), 0o600))
	}

	t.Run("a data-plane mount", func(t *testing.T) {
		ms := newUserManagementForRoutes(t, "")
		prev := areaMintCredentialDir
		t.Cleanup(func() { areaMintCredentialDir = prev })
		areaMintCredentialDir = t.TempDir()
		mount(t, areaMintCredentialDir, "automation", automation)
		registerServiceTokenHandler(identity.ServiceTokenCeilingObserve)

		require.Equal(t, http.StatusUnauthorized, post(t, fleet, `{"authorities":["identity:session-standing"]}`))
		require.Equal(t, http.StatusForbidden, post(t, automation, `{"authorities":["identity:session-standing"]}`),
			"automation's credential obtained the fleet manager's authority")

		rec := httptest.NewRecorder()
		ms.MetricsHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
		require.Contains(t, rec.Body.String(), `_area_mint_requests_total{area="fleet-manager",result="issued"} 0`)
		require.Contains(t, rec.Body.String(), `_area_mint_requests_total{area="other",result="bad_credential"} 1`)
	})

	t.Run("the fleet manager's own mount", func(t *testing.T) {
		ms := newUserManagementForRoutes(t, "")
		prev := areaMintCredentialDir
		t.Cleanup(func() { areaMintCredentialDir = prev })
		areaMintCredentialDir = t.TempDir()
		mount(t, areaMintCredentialDir, auth.FleetManagerCaller, fleet)
		registerServiceTokenHandler(identity.ServiceTokenCeilingObserve)

		require.Equal(t, http.StatusForbidden, post(t, fleet, `{"authorities":["tenant:read"]}`))
		require.Equal(t, http.StatusForbidden, post(t, fleet, `{"authorities":["*"]}`))

		rec := httptest.NewRecorder()
		ms.MetricsHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
		require.Contains(t, rec.Body.String(), `_area_mint_requests_total{area="fleet-manager",result="over_ceiling"} 1`)
		require.Contains(t, rec.Body.String(), `_area_mint_requests_total{area="fleet-manager",result="wildcard"} 1`)
	})
}
