// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sim

import (
	"encoding/json"
	"testing"
)

func TestAirpulseMapPinsMatchThePublishedStations(t *testing.T) {
	m := NewAirpulse(fixtureSeed, Load{}).Manifest()
	if len(m.Dashboards) != 1 || m.Dashboards[0].Token != AirpulseDashboardToken {
		t.Fatalf("want one Airpulse dashboard, got %v", m.Dashboards)
	}
	var board dashboardDefinition
	if err := json.Unmarshal([]byte(m.Dashboards[0].Definition), &board); err != nil {
		t.Fatal(err)
	}
	names := make(map[string]string)
	for _, d := range m.Expand(m.Seed) {
		names[d.Token] = d.Name
	}
	for _, w := range board.Widgets {
		if w.Id != "ap-map" {
			continue
		}
		for _, spot := range w.Options["hotspots"].([]any) {
			pin := spot.(map[string]any)
			token := pin["deviceToken"].(string)
			if name, ok := names[token]; !ok || name != pin["label"] {
				t.Errorf("pin %q does not match a unique named station: %v", token, pin)
			}
			delete(names, token)
		}
		if len(names) != 0 {
			t.Errorf("stations missing from the map: %v", names)
		}
		return
	}
	t.Fatal("dashboard is missing its station map")
}
