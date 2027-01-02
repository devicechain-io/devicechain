// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"testing"

	"sigs.k8s.io/yaml"
)

type listenerLine struct {
	Listener      string `json:"listener"`
	Authenticates string `json:"authenticates"`
	Automation    string `json:"automation"`
}

type listenerInventory struct {
	Services       []listenerLine `json:"services"`
	Infrastructure []listenerLine `json:"infrastructure"`
}

func readListenerInventory(t *testing.T) listenerInventory {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "listener-inventory.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var inv listenerInventory
	if err := yaml.UnmarshalStrict(b, &inv); err != nil {
		t.Fatal(err)
	}
	for _, l := range append(slices.Clone(inv.Services), inv.Infrastructure...) {
		if l.Listener == "" || l.Authenticates == "" || (l.Automation != "allowed" && l.Automation != "denied") {
			t.Fatalf("incomplete inventory line %+v", l)
		}
	}
	return inv
}

// inventoryLine is the line covering listener (<Service>/<port name>), the first match in file
// order, so a specific line wins over a wildcard after it.
func (inv listenerInventory) inventoryLine(listener string) (listenerLine, bool) {
	for _, l := range inv.Services {
		if ok, _ := path.Match(l.Listener, listener); ok {
			return l, true
		}
	}
	return listenerLine{}, false
}

// renderedServicePorts is every Service port in docs as <Service>/<port name>, with a port that
// an extraPorts entry declared spelled <Service>/<extraPorts>.
func renderedServicePorts(docs []map[string]interface{}, extra map[string]bool) map[string]float64 {
	out := map[string]float64{}
	for _, d := range docs {
		if d["kind"] != "Service" {
			continue
		}
		svc := d["metadata"].(map[string]interface{})["name"].(string)
		ports, _ := d["spec"].(map[string]interface{})["ports"].([]interface{})
		for _, p := range ports {
			pm := p.(map[string]interface{})
			name, _ := pm["name"].(string)
			if extra[svc+"/"+name] {
				name = "<extraPorts>"
			}
			out[svc+"/"+name], _ = pm["port"].(float64)
		}
	}
	return out
}

// Every Service port the chart renders, in the shapes that add ports (the full profile, an
// operator's extraPorts, the MQTT load balancer), has a line in the listener inventory saying how it
// authenticates. A new port without one is red.
func TestEveryListenerIsInTheInventory(t *testing.T) {
	inv := readListenerInventory(t)
	for name, tc := range map[string]struct {
		mutate func(vals map[string]interface{})
		extra  map[string]bool
		want   string // a listener this shape must render, so the variant is not vacuous
	}{
		"profile full": {mutate: func(map[string]interface{}) {}, want: "automation/graphql"},
		"an extraPorts entry": {
			mutate: func(vals map[string]interface{}) {
				setValue(vals, "functionalAreas.device-state.extraPorts", []interface{}{map[string]interface{}{"name": "custom", "port": 9555}})
			},
			extra: map[string]bool{"device-state/custom": true},
			want:  "device-state/<extraPorts>",
		},
		"the MQTT load balancer": {
			mutate: func(vals map[string]interface{}) {
				setValue(vals, "instance.config.infrastructure.nats.tls.enabled", true)
				setValue(vals, "mqttExposure", map[string]interface{}{"mode": "loadbalancer", "host": "mqtt.example.com", "brokerTLSConfirmed": true})
			},
			want: "dc-nats-mqtt-lb/mqtts",
		},
		"the HTTPS device address": {
			mutate: func(vals map[string]interface{}) {
				setValue(vals, "eventSources.deviceHttps.secretName", "device-https-tls")
			},
			want: "event-sources-device-https/device-https",
		},
	} {
		t.Run(name, func(t *testing.T) {
			vals := helmValues(boundState(t))
			tc.mutate(vals)
			ports := renderedServicePorts(renderChartDocs(t, shippedChart(t), vals), tc.extra)
			if _, ok := ports[tc.want]; !ok {
				t.Fatalf("the control failed: %s did not render (%v)", tc.want, ports)
			}
			for listener := range ports {
				if _, ok := inv.inventoryLine(listener); !ok {
					t.Errorf("%s has no line in testdata/listener-inventory.yaml: say how it authenticates", listener)
				}
			}
		})
	}
}

// The inventory's `automation: allowed` lines are exactly what the automation egress policy admits:
// each pod-selector peer resolved through its Service to <Service>/<port name>, the relational
// store and DNS. A policy that grows a peer, or an inventory line flipped to allowed, is red.
func TestTheInventoryAgreesWithTheAutomationPolicy(t *testing.T) {
	inv := readListenerInventory(t)
	if !slices.ContainsFunc(inv.Infrastructure, func(l listenerLine) bool { return l.Listener == "nats/mqtt-ws" && l.Automation == "denied" }) {
		t.Fatal("the private WebSocket listener must deny automation")
	}
	vals := helmValues(boundState(t))
	setValue(vals, "networkPolicy.enabled", true)
	docs := renderChartDocs(t, shippedChart(t), vals)

	// Service port number -> port name, per area.
	portNames := map[string]map[float64]string{}
	for _, d := range docs {
		if d["kind"] != "Service" {
			continue
		}
		svc := d["metadata"].(map[string]interface{})["name"].(string)
		portNames[svc] = map[float64]string{}
		for _, p := range d["spec"].(map[string]interface{})["ports"].([]interface{}) {
			pm := p.(map[string]interface{})
			portNames[svc][pm["port"].(float64)] = pm["name"].(string)
		}
	}
	var got []string
	for _, d := range docs {
		if d["kind"] != "NetworkPolicy" || d["metadata"].(map[string]interface{})["name"] != "acme-automation-egress" {
			continue
		}
		for _, r := range d["spec"].(map[string]interface{})["egress"].([]interface{}) {
			rule := r.(map[string]interface{})
			for _, peer := range rule["to"].([]interface{}) {
				pm := peer.(map[string]interface{})
				for _, p := range rule["ports"].([]interface{}) {
					port := p.(map[string]interface{})["port"].(float64)
					switch {
					case pm["podSelector"] != nil:
						area := pm["podSelector"].(map[string]interface{})["matchLabels"].(map[string]interface{})["devicechain.io/functional-area"].(string)
						name, ok := portNames[area][port]
						if !ok {
							t.Fatalf("the policy admits %s:%v, which no Service port names", area, port)
						}
						got = append(got, area+"/"+name)
					case port == 53:
						got = append(got, "dns")
					default:
						got = append(got, "postgres/rdb")
					}
				}
			}
		}
	}
	slices.Sort(got)
	got = slices.Compact(got)
	var want []string
	for _, l := range append(slices.Clone(inv.Services), inv.Infrastructure...) {
		if l.Automation == "allowed" {
			want = append(want, l.Listener)
		}
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("the automation policy admits %v; the inventory allows %v", got, want)
	}
	if len(got) == 0 {
		t.Fatal("the control failed: no automation policy rendered")
	}
}
