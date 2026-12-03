// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMQTT5PreviewChartExposure(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		values               map[string]interface{}
		wantService, wantTLS bool
		wantError            string
	}{
		{name: "default off"},
		{name: "internal", values: map[string]interface{}{"enabled": true}, wantService: true},
		{name: "external plaintext", values: map[string]interface{}{"enabled": true, "exposure": "loadbalancer"}, wantError: "mqtt5Preview.tlsSecretName"},
		{name: "external TLS", values: map[string]interface{}{"enabled": true, "exposure": "loadbalancer", "tlsSecretName": "mqtt5-cert"}, wantService: true, wantTLS: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vals := helmValues(boundState(t))
			if tc.values != nil {
				vals["mqtt5Preview"] = tc.values
			}
			docs, err := renderChartDocsE(t, shippedChart(t), vals)
			if tc.wantError != "" {
				require.ErrorContains(t, err, tc.wantError)
				return
			}
			require.NoError(t, err)
			ports := renderedServicePorts(docs, nil)
			port, found := ports["dc-mqtt5-frontend/mqtt5"]
			require.Equal(t, tc.wantService, found)
			if tc.wantService {
				wantPort := float64(1884)
				if tc.wantTLS {
					wantPort = 8884
				}
				require.Equal(t, wantPort, port)
			}
		})
	}
}
