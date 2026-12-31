// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import "testing"

// The switch is an environment variable of ai-inference alone, never a configuration key: a pod of
// the previous release refuses a key it does not know and would not start during the rollout.
func TestAssistantPreviewReachesOnlyAiInference(t *testing.T) {
	st := automationChartState(t, "full")
	for _, on := range []bool{false, true} {
		st.ValuesOverlay = map[string]interface{}{"consoleAssistantPreview": map[string]interface{}{"enabled": on}}
		seen := 0
		for _, d := range renderChartDocs(t, shippedChart(t), authoringValues(st)) {
			if d["kind"] != "Deployment" {
				continue
			}
			name := d["metadata"].(map[string]interface{})["name"].(string)
			if value, set := containerEnv(d)["DC_ASSISTANT_PREVIEW"]; set {
				seen++
				if !on || name != "ai-inference" || value != "true" {
					t.Errorf("enabled=%t: %s has %v", on, name, value)
				}
			}
		}
		if on && seen != 1 {
			t.Errorf("the switch reached %d deployments", seen)
		}
	}
}
