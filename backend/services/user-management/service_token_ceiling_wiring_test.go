// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-user-management/identity"
	"github.com/prometheus/client_golang/prometheus"
)

func TestStartupRejectsInvalidAlarmOwnersPreview(t *testing.T) {
	old := Microservice
	t.Cleanup(func() { Microservice = old })
	Microservice = &core.Microservice{MicroserviceConfigurationRaw: []byte("{")}

	for _, invalid := range []string{"TRUE", "1", " true", "False"} {
		t.Setenv("DC_ALARM_OWNERS_PREVIEW", invalid)
		err := lifecycleCallbacks().Initializer.Postprocess(context.Background())
		if err == nil || !strings.Contains(err.Error(), "DC_ALARM_OWNERS_PREVIEW") {
			t.Fatalf("startup with preview %q returned %v, want an invalid preview error", invalid, err)
		}
	}
}

func TestStartupRejectsInvalidServiceTokenCeilingMode(t *testing.T) {
	old := Microservice
	t.Cleanup(func() { Microservice = old })
	Microservice = &core.Microservice{MicroserviceConfigurationRaw: []byte("{")}

	for _, invalid := range []string{"invalid", ""} {
		t.Setenv("DC_SERVICE_TOKEN_CEILING_MODE", invalid)
		err := lifecycleCallbacks().Initializer.Postprocess(context.Background())
		if err == nil || !strings.Contains(err.Error(), "DC_SERVICE_TOKEN_CEILING_MODE=") {
			t.Fatalf("startup with mode %q returned %v, want an invalid ceiling mode error", invalid, err)
		}
	}
}

func TestServiceTokenCeilingModeAtStartup(t *testing.T) {
	for _, tc := range []struct {
		name, env string
		want      identity.ServiceTokenCeilingMode
	}{
		{"unset", "", "observe"},
		{"explicit observe", "observe", "observe"},
		{"explicit enforce", "enforce", "enforce"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("DC_SERVICE_TOKEN_CEILING_MODE", tc.env)
			if tc.env == "" {
				if err := os.Unsetenv("DC_SERVICE_TOKEN_CEILING_MODE"); err != nil {
					t.Fatal(err)
				}
			}
			mode, err := readServiceTokenCeilingMode()
			if err != nil || mode != tc.want {
				t.Fatalf("startup mode = %q, %v, want %q", mode, err, tc.want)
			}

			ms := newUserManagementForRoutes(t, "")
			reg := prometheus.NewRegistry()
			ms.UseMetricsRegistry(reg)
			ms.InstanceConfiguration.Infrastructure.ServiceAuth.Secret = "test-secret"
			registerServiceTokenHandler(mode)
			families, err := reg.Gather()
			if err != nil {
				t.Fatal(err)
			}
			modeReported := false
			for _, family := range families {
				if family.GetName() != "devicechain_usermanagement_service_token_ceiling_mode" {
					continue
				}
				metrics := family.GetMetric()
				if len(metrics) != 1 || metrics[0].GetGauge().GetValue() != 1 {
					t.Fatalf("unexpected ceiling mode metric: %v", family)
				}
				labels := metrics[0].GetLabel()
				modeReported = len(labels) == 1 && labels[0].GetName() == "mode" && labels[0].GetValue() == string(tc.want)
			}
			if !modeReported {
				t.Fatalf("ceiling mode gauge did not report %q", tc.want)
			}

			if tc.want == identity.ServiceTokenCeilingEnforce {
				t.Setenv("DC_SERVICE_TOKEN_CEILING_MODE", "observe")
				req := httptest.NewRequest(http.MethodPost, auth.ServiceTokenPath,
					strings.NewReader(`{"subject":"event-management","authorities":["command:write"]}`))
				req.Header.Set(auth.ServiceSecretHeader, "test-secret")
				rec := httptest.NewRecorder()
				internalAuthMux().ServeHTTP(rec, req)
				if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "SERVICE_TOKEN_CEILING_VIOLATION") {
					t.Fatalf("registered enforce handler returned %d, %s", rec.Code, rec.Body.String())
				}
			}
		})
	}
}
