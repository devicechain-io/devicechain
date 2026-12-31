// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import "testing"

// Each switch is an environment variable of one service, never a configuration key: a pod of the
// previous release refuses a key it does not know and would not start during the rollout. They are
// independent, so answers can be on while proposals still wait for the rollout to finish.
func TestAssistantPreviewsReachOnlyTheirService(t *testing.T) {
	st := automationChartState(t, "full")
	switches := []struct{ value, env, area string }{
		{"consoleAssistantPreview", "DC_ASSISTANT_PREVIEW", "ai-inference"},
		{"consoleAssistantProposalsPreview", "DC_ASSISTANT_PROPOSALS", "user-management"},
	}
	for _, on := range []string{"", switches[0].value, switches[1].value} {
		st.ValuesOverlay = map[string]interface{}{}
		for _, s := range switches {
			st.ValuesOverlay[s.value] = map[string]interface{}{"enabled": s.value == on}
		}
		if on == "" {
			st.ValuesOverlay = nil // as shipped
		}
		seen := map[string]int{}
		for _, d := range renderChartDocs(t, shippedChart(t), authoringValues(st)) {
			if d["kind"] != "Deployment" {
				continue
			}
			name := d["metadata"].(map[string]interface{})["name"].(string)
			for _, s := range switches {
				if value, set := containerEnv(d)[s.env]; set {
					seen[s.value]++
					if on != s.value || name != s.area || value != "true" {
						t.Errorf("on=%q: %s has %s=%v", on, name, s.env, value)
					}
				}
			}
		}
		if on != "" && seen[on] != 1 {
			t.Errorf("%s reached %d deployments", on, seen[on])
		}
	}
}
