// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package assets

import (
	"io/fs"
	"regexp"
	"testing"
)

// Check the module embedded in dcctl even where providers are unavailable.
// The mocked plans check the resulting Helm values and network policy.
func TestMQTTWebSocketClusterIP(t *testing.T) {
	src, err := fs.ReadFile(OpenTofu(), "modules/nats/main.tf")
	if err != nil {
		t.Fatal(err)
	}
	service := regexp.MustCompile(`(?ms)^resource "kubernetes_service_v1" "mqtt_websocket" \{.*?^\}`).Find(src)
	if !regexp.MustCompile(`(?m)^    type\s*= "ClusterIP"$`).Match(service) {
		t.Fatal("MQTT WebSocket Service must be ClusterIP")
	}
}

func TestMQTTWebSocketOffByDefault(t *testing.T) {
	for path, name := range map[string]string{
		"instance/variables.tf": "nats_mqtt_websocket",
		"modules/nats/main.tf":  "mqtt_websocket",
	} {
		src, err := fs.ReadFile(OpenTofu(), path)
		if err != nil {
			t.Fatal(err)
		}
		off := regexp.MustCompile(`(?ms)^variable "` + name + `" \{[^}]*default\s*= false\s*\}`)
		if !off.Match(src) {
			t.Errorf("%s must default MQTT WebSocket off", path)
		}
	}
	src, err := fs.ReadFile(OpenTofu(), "instance/main.tf")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`(?m)^  mqtt_websocket\s*= var\.nats_mqtt_websocket$`).Match(src) {
		t.Error("instance must pass its listener switch to the broker")
	}
	src, err = fs.ReadFile(OpenTofu(), "modules/nats/main.tf")
	if err != nil {
		t.Fatal(err)
	}
	listener := regexp.MustCompile(`(?ms)^  websocket_merge = \{.*?^  \}`).Find(src)
	if !regexp.MustCompile(`(?m)^    \} : k => v if var\.mqtt_websocket$`).Match(listener) {
		t.Error("broker configuration must omit websocket unless explicitly enabled")
	}
}
