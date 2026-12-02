// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package assets

import (
	"encoding/json"
	"io/fs"
	"testing"
)

// Unknown is a separate numeric result, not a zero or an empty time series that
// Grafana could reduce to the last known zero during a rolling upgrade.
func TestDashboardLeaseUnknownRendering(t *testing.T) {
	raw, err := fs.ReadFile(HelmChart(), "dashboards/messaging.json")
	if err != nil {
		t.Fatal(err)
	}
	var board struct {
		Panels []struct {
			ID          int `json:"id"`
			FieldConfig struct {
				Defaults struct {
					NoValue  string   `json:"noValue"`
					Min      *float64 `json:"min"`
					Mappings []struct {
						Type    string `json:"type"`
						Options map[string]struct {
							Text  string `json:"text"`
							Color string `json:"color"`
						} `json:"options"`
					} `json:"mappings"`
				} `json:"defaults"`
			} `json:"fieldConfig"`
		} `json:"panels"`
	}
	if err := json.Unmarshal(raw, &board); err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, panel := range board.Panels {
		if panel.ID != 103 && panel.ID != 109 {
			continue
		}
		seen++
		defaults := panel.FieldConfig.Defaults
		if defaults.NoValue != "Unknown" {
			t.Errorf("panel %d: missing data must display Unknown", panel.ID)
		}
		if defaults.Min != nil && *defaults.Min > -1 {
			t.Errorf("panel %d: unknown must remain visible on the axis", panel.ID)
		}
		mapped := false
		for _, mapping := range defaults.Mappings {
			value, ok := mapping.Options["-1"]
			if mapping.Type == "value" && ok && value.Text == "Unknown" && value.Color == "gray" {
				mapped = true
			}
			if _, ok := mapping.Options["0"]; ok {
				t.Errorf("panel %d: a fully covered zero must remain numeric", panel.ID)
			}
		}
		if !mapped {
			t.Errorf("panel %d: -1 must display Unknown in gray", panel.ID)
		}
	}
	if seen != 2 {
		t.Fatal("both lease panels must remain present")
	}
}
