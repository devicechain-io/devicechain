// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package charttest

import (
	"encoding/json"
	"io"
	"maps"
	"reflect"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/yaml"
)

const mqttWSIngress = "ingress: {enabled: true, host: devices.example.org}\n"
const mqttWSOn = "mqttWebSocket: {enabled: true}\n"

func TestMQTTWebSocketRouteOff(t *testing.T) {
	base, err := renderWithRootKeyLookup(t, inlineRoot+mqttWSIngress, nil)
	noError(t, err)
	off, err := renderWithRootKeyLookup(t, inlineRoot+mqttWSIngress+"mqttWebSocket: {enabled: false}\n", nil)
	noError(t, err)
	if !maps.Equal(base, off) {
		t.Fatal("setting mqttWebSocket.enabled=false changed the rendered manifests")
	}
	for name, manifest := range base {
		if strings.Contains(manifest, "-mqtt-ws") || strings.Contains(manifest, "value: /mqtt") {
			t.Errorf("%s exposes MQTT over WebSocket by default", name)
		}
	}
}

func TestMQTTWebSocketConsoleSettings(t *testing.T) {
	for _, tc := range []struct {
		name, values string
		enabled      bool
	}{
		{"default", "", false},
		{"off", "mqttWebSocket: {enabled: false}\n", false},
		{"on", mqttWSOn, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files, err := renderWithRootKeyLookup(t, inlineRoot+mqttWSIngress+tc.values, nil)
			noError(t, err)
			body := files["devicechain/templates/frontend.yaml"]
			configs := decodeKind[corev1.ConfigMap](t, body, "ConfigMap")
			if !tc.enabled {
				if len(configs) != 0 || strings.Contains(body, "wss://") || strings.Contains(body, "public-settings") {
					t.Fatal("Console receives WebSocket settings while disabled")
				}
				return
			}

			deployments := decodeKind[appsv1.Deployment](t, body, "Deployment")
			if len(deployments) != 1 || len(configs) != 1 {
				t.Fatal("expected one frontend Deployment and one settings ConfigMap")
			}
			pod := deployments[0].Spec.Template.Spec
			var volume string
			for _, mount := range pod.Containers[0].VolumeMounts {
				if mount.MountPath == "/usr/share/nginx/html/console-settings" && mount.ReadOnly {
					volume = mount.Name
				}
			}
			for _, v := range pod.Volumes {
				if v.Name == volume && v.ConfigMap != nil && v.ConfigMap.Name == configs[0].Name {
					var settings map[string]string
					noError(t, json.Unmarshal([]byte(configs[0].Data["settings.json"]), &settings))
					if !maps.Equal(settings, map[string]string{"mqttWebSocketUrl": "wss://devices.example.org/mqtt"}) {
						t.Errorf("unexpected public settings: %v", settings)
					}
					return
				}
			}
			t.Fatal("Console lacks the mounted public settings")
		})
	}
}

func TestMQTTWebSocketRequiresHTTPS(t *testing.T) {
	for name, ingress := range map[string]string{
		"no Gateway": "enabled: false",
		"no TLS":     "enabled: true, tls: {enabled: false}",
		"no host":    "enabled: true, host: null",
		"blank host": "enabled: true, host: ' '",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := renderWithRootKeyLookup(t, inlineRoot+mqttWSOn+"ingress: {"+ingress+"}\n", nil)
			refusedNaming(t, err, "mqttWebSocket.enabled needs", "ingress.host", "ingress.tls.enabled")
		})
	}
}

func TestMQTTWebSocketBrokerNamespace(t *testing.T) {
	input := inlineRoot + "      nats: {hostname: dc-nats.dci-other}\n" + mqttWSIngress + mqttWSOn
	_, err := renderWithRootKeyLookup(t, input, nil)
	refusedNaming(t, err, "mqttWebSocket.enabled", "namespace")
}

func TestMQTTWebSocketRoute(t *testing.T) {
	// Match the whole spec: another parent, an alternate match or a rewrite
	// would bypass the restriction. Exact /mqtt beats the web PathPrefix /.
	for _, broker := range []string{"dc-nats", "custom.dci-devicechain.svc.cluster.local"} {
		t.Run(broker, func(t *testing.T) {
			input := inlineRoot + "      nats: {hostname: " + broker + "}\n" + mqttWSIngress + mqttWSOn
			files, err := renderWithRootKeyLookup(t, input, nil)
			noError(t, err)
			service, _, _ := strings.Cut(broker, ".")
			service += "-mqtt-ws"
			var want map[string]any
			expected := `parentRefs:
  - name: devicechain
    sectionName: https
hostnames: [devices.example.org]
rules:
  - matches:
      - path: {type: Exact, value: /mqtt}
    filters:
      - type: ResponseHeaderModifier
        responseHeaderModifier:
          set:
            - name: Strict-Transport-Security
              value: "max-age=31536000; includeSubDomains"
    backendRefs:
      - name: ` + service + `
        port: 8083
`
			noError(t, yaml.NewYAMLOrJSONDecoder(strings.NewReader(expected), 4096).Decode(&want))

			var routes int
			for name, manifest := range files {
				if !strings.HasSuffix(name, ".yaml") {
					continue
				}
				decoder := yaml.NewYAMLOrJSONDecoder(strings.NewReader(manifest), 4096)
				for {
					var doc struct {
						Kind     string
						Metadata struct{ Name, Namespace string }
						Spec     map[string]any
					}
					if err := decoder.Decode(&doc); err == io.EOF {
						break
					} else if err != nil {
						t.Fatalf("%s: %v", name, err)
					}
					if !strings.HasSuffix(doc.Kind, "Route") {
						continue
					}
					rules, _ := doc.Spec["rules"].([]any)
					if len(rules) > 16 {
						t.Errorf("%s has %d rules", doc.Metadata.Name, len(rules))
					}
					for _, rule := range rules {
						backends, _ := rule.(map[string]any)["backendRefs"].([]any)
						for _, backend := range backends {
							if backend.(map[string]any)["name"] != service {
								continue
							}
							routes++
							if doc.Kind != "HTTPRoute" || doc.Metadata.Namespace != "dci-devicechain" || !reflect.DeepEqual(doc.Spec, want) {
								t.Errorf("unexpected %s %v for %s: %#v, want %#v", doc.Kind, doc.Metadata, service, doc.Spec, want)
							}
						}
					}
				}
			}
			if routes != 1 {
				t.Errorf("got %d references to %s, want exactly one", routes, service)
			}
		})
	}
}
