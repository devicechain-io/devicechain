// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"testing"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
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
			if tc.wantService {
				setValue(vals, "instance.config.infrastructure.nats.mqttFailClosed", true)
			}
			if tc.wantTLS {
				setValue(vals, "instance.config.infrastructure.nats.tls.enabled", true)
				setValue(vals, "mqtt5Preview.brokerTLS", true)
			}
			docs, err := renderChartDocsE(t, shippedChart(t), vals)
			if tc.wantError != "" {
				require.ErrorContains(t, err, tc.wantError)
				return
			}
			require.NoError(t, err)
			ports := renderedServicePorts(docs, nil)
			listener := "dc-mqtt5-frontend/mqtt5"
			if tc.wantTLS {
				listener = "dc-mqtt5-frontend-public/mqtt5"
			}
			port, found := ports[listener]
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

func TestMQTT5PublicServiceCannotSelectPreviousPlaintextPods(t *testing.T) {
	render := func(external bool) (map[string]string, map[string]string, []interface{}, string) {
		vals := helmValues(boundState(t))
		setValue(vals, "mqtt5Preview.enabled", true)
		setValue(vals, "instance.config.infrastructure.nats.mqttFailClosed", true)
		if external {
			setValue(vals, "mqtt5Preview.exposure", "loadbalancer")
			setValue(vals, "mqtt5Preview.tlsSecretName", "mqtt5-cert")
			setValue(vals, "instance.config.infrastructure.nats.tls.enabled", true)
			setValue(vals, "mqtt5Preview.brokerTLS", true)
		}
		var pod, selector map[string]string
		var ports []interface{}
		var target string
		for _, doc := range renderChartDocs(t, shippedChart(t), vals) {
			name, _, _ := unstructured.NestedString(doc, "metadata", "name")
			if name != "dc-mqtt5-frontend" && name != "dc-mqtt5-frontend-public" {
				continue
			}
			switch doc["kind"] {
			case "Deployment":
				strategy, _, _ := unstructured.NestedString(doc, "spec", "strategy", "type")
				require.Equal(t, "Recreate", strategy, "listener revisions must not overlap during upgrade")
				pod, _, _ = unstructured.NestedStringMap(doc, "spec", "template", "metadata", "labels")
				containers, _, _ := unstructured.NestedSlice(doc, "spec", "template", "spec", "containers")
				ports, _, _ = unstructured.NestedSlice(containers[0].(map[string]interface{}), "ports")
			case "Service":
				selector, _, _ = unstructured.NestedStringMap(doc, "spec", "selector")
				servicePorts, _, _ := unstructured.NestedSlice(doc, "spec", "ports")
				target, _, _ = unstructured.NestedString(servicePorts[0].(map[string]interface{}), "targetPort")
			}
		}
		require.NotEmpty(t, pod)
		require.NotEmpty(t, selector)
		require.NotEmpty(t, target)
		return pod, selector, ports, target
	}
	plainPod, _, plainPorts, _ := render(false)
	tlsPod, externalSelector, tlsPorts, tlsTarget := render(true)
	selects := func(pod map[string]string) bool {
		for k, v := range externalSelector {
			if pod[k] != v {
				return false
			}
		}
		return true
	}
	hasPort := func(ports []interface{}, target string) bool {
		for _, p := range ports {
			if p.(map[string]interface{})["name"] == target {
				return true
			}
		}
		return false
	}
	require.True(t, selects(tlsPod))
	require.True(t, hasPort(tlsPorts, tlsTarget))
	require.False(t, selects(plainPod))
	require.False(t, hasPort(plainPorts, tlsTarget))
}

func TestPreviewRequiresTheProductionFailClosedStore(t *testing.T) {
	vals := helmValues(boundState(t))
	setValue(vals, "mqtt5Preview.enabled", true)
	_, err := renderChartDocsE(t, shippedChart(t), vals)
	require.ErrorContains(t, err, "mqttFailClosed")
}
