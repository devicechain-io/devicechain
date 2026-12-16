// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

func TestDeviceAffinityRefusesStartup(t *testing.T) {
	for _, tc := range []struct {
		name string
		json string
		want []string
	}{
		{"on", `"on"`, []string{"projection.deviceAffinity=on refused", "names no relational store login", "legacy role"}},
		{"unknown", `"auto"`, []string{"projection.deviceAffinity", "off or on"}},
		{"uppercase off", `"OFF"`, []string{"projection.deviceAffinity", "off or on"}},
		{"uppercase on", `"ON"`, []string{"projection.deviceAffinity", "off or on"}},
		{"padded", `" off "`, []string{"projection.deviceAffinity", "off or on"}},
		{"newline", `"on\n"`, []string{"projection.deviceAffinity", "off or on"}},
		{"whitespace", `"   "`, []string{"projection.deviceAffinity", "off or on"}},
		{"empty", `""`, []string{"projection.deviceAffinity", "off or on"}},
		{"null", `null`, []string{"projection.deviceAffinity", "off or on"}},
		{"boolean", `false`, []string{"projection.deviceAffinity", "off or on"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			savedMS, savedConfig, savedSvc := Microservice, Configuration, Svc
			t.Cleanup(func() { Microservice, Configuration, Svc = savedMS, savedConfig, savedSvc })
			// Only the mounted document is present. Refusal must precede construction
			// of the managers and starting the instance auth gate.
			Microservice = &core.Microservice{MicroserviceConfigurationRaw: []byte(`{"projection":{"deviceAffinity":` + tc.json + `}}`)}
			Svc = nil
			var err error
			require.NotPanics(t, func() {
				err = afterMicroserviceInitialized(context.Background())
			}, "startup must refuse the setting before it needs dependencies")
			for _, part := range tc.want {
				require.ErrorContains(t, err, part)
			}
			require.Nil(t, Svc)
		})
	}
}
