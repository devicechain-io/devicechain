// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-dashboard-management/model"
	"github.com/devicechain-io/dc-dashboard-management/sharecheck"
	mscfg "github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/sharelink"
	"github.com/stretchr/testify/require"
)

func shareInfra() mscfg.InfrastructureConfiguration {
	infra := mscfg.InfrastructureConfiguration{}
	infra.UserManagement.Hostname, infra.UserManagement.Port, infra.UserManagement.InternalPort = "user-management", 8080, 8082
	infra.DeviceManagement.Hostname, infra.DeviceManagement.Port = "device-management", 8080
	infra.ServiceAuth.Secret = "test-secret"
	infra.Secrets.RootKey = base64.StdEncoding.EncodeToString(make([]byte, 32))
	infra.Http.TrustedProxies = []string{"10.42.0.0/16"}
	return infra
}

func TestShareLinksAreOffUnlessTenantsAreNamed(t *testing.T) {
	prevMS, prevAPI := Microservice, Api
	t.Cleanup(func() { Microservice, Api = prevMS, prevAPI })
	Microservice = &core.Microservice{FunctionalArea: "dashboard-management", Readiness: core.NewReadinessGate()}
	Api = model.NewApi(nil)
	t.Setenv(envShareLinkTenants, "")
	infra := shareInfra()
	infra.Http.TrustedProxies = nil
	require.NoError(t, wireShareLinks(infra))
	require.Nil(t, Api.ShareLinks)
	_, pattern := Microservice.Mux().Handler(httptest.NewRequest(http.MethodPost, sharelink.PublicPath, nil))
	require.Empty(t, pattern, "the public endpoint is served with share links off")

	t.Setenv(envShareLinkTenants, "acme, globex")
	require.NoError(t, wireShareLinks(shareInfra()))
	require.Equal(t, map[string]bool{"acme": true, "globex": true}, Api.ShareLinks.Tenants)
	rec := httptest.NewRecorder()
	Microservice.Mux().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, sharelink.PublicPath, nil))
	require.Equal(t, http.StatusMethodNotAllowed, rec.Code)
}

func TestEnabledShareLinksRequireTrustedProxies(t *testing.T) {
	prevMS, prevAPI := Microservice, Api
	t.Cleanup(func() { Microservice, Api = prevMS, prevAPI })
	Microservice = &core.Microservice{FunctionalArea: "dashboard-management", Readiness: core.NewReadinessGate()}
	Api = model.NewApi(nil)
	t.Setenv(envShareLinkTenants, "acme")
	t.Setenv(envShareLinkEpoch, "")
	infra := shareInfra()
	infra.Http.TrustedProxies = nil
	require.ErrorContains(t, wireShareLinks(infra), "infrastructure.http.trustedProxies")
	require.Nil(t, Api.ShareLinks)
}

func TestEnabledShareLinksRejectMalformedPeerHostname(t *testing.T) {
	prevMS, prevAPI := Microservice, Api
	t.Cleanup(func() { Microservice, Api = prevMS, prevAPI })
	t.Setenv(envShareLinkTenants, "acme")
	t.Setenv(envShareLinkEpoch, "")
	for _, tc := range []struct {
		host, wantHost string
	}{
		{"   ", ""},
		{"device management", ""},
		{"device..svc", ""},
		{"-device", ""},
		{"device:8080", ""},
		{"device/path", ""},
		{"device-management.ns.svc", "device-management.ns.svc"},
		{"2001:db8::1", "[2001:db8::1]"},
	} {
		t.Run(tc.host, func(t *testing.T) {
			Microservice = &core.Microservice{FunctionalArea: "dashboard-management", Readiness: core.NewReadinessGate()}
			Api = model.NewApi(nil)
			infra := shareInfra()
			infra.DeviceManagement.Hostname = tc.host
			err := wireShareLinks(infra)
			_, pattern := Microservice.Mux().Handler(httptest.NewRequest(http.MethodPost, sharelink.PublicPath, nil))
			if tc.wantHost == "" {
				require.ErrorContains(t, err, "infrastructure.deviceManagement.hostname")
				require.Nil(t, Api.ShareLinks)
				require.Empty(t, pattern)
				return
			}
			require.NoError(t, err)
			require.NotEmpty(t, pattern)
			peer := Api.ShareLinks.Owners.(*sharecheck.SharePeers)
			require.Equal(t, fmt.Sprintf("http://%s:%d%s", tc.wantHost, sharelink.InternalPort, sharelink.EligibilityPath), peer.EligibilityURL)
		})
	}
}

func TestShareLinkSettingsFailClosed(t *testing.T) {
	prevMS, prevAPI := Microservice, Api
	t.Cleanup(func() { Microservice, Api = prevMS, prevAPI })
	for name, set := range map[string]func(*mscfg.InfrastructureConfiguration){
		"a tenant list that is not tokens": func(*mscfg.InfrastructureConfiguration) { t.Setenv(envShareLinkTenants, "acme,,x y") },
		"a bad epoch":                      func(*mscfg.InfrastructureConfiguration) { t.Setenv(envShareLinkEpoch, "Not-An-Epoch") },
		"no root key":                      func(i *mscfg.InfrastructureConfiguration) { i.Secrets.RootKey = "" },
		"no service secret":                func(i *mscfg.InfrastructureConfiguration) { i.ServiceAuth.Secret = "" },
		"no device-management":             func(i *mscfg.InfrastructureConfiguration) { i.DeviceManagement.Hostname = "" },
	} {
		t.Run(name, func(t *testing.T) {
			Microservice = &core.Microservice{FunctionalArea: "dashboard-management", Readiness: core.NewReadinessGate()}
			Api = model.NewApi(nil)
			t.Setenv(envShareLinkTenants, "acme")
			t.Setenv(envShareLinkEpoch, "")
			infra := shareInfra()
			set(&infra)
			err := wireShareLinks(infra)
			require.Error(t, err)
			require.False(t, strings.Contains(err.Error(), infra.Secrets.RootKey) && infra.Secrets.RootKey != "")
			require.Nil(t, Api.ShareLinks)
		})
	}
}
