// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes/fake"
)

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

func TestAssistantSwitchesNeedEveryPodAtV23(t *testing.T) {
	for _, value := range []string{"consoleAssistantPreview"} {
		for running, refused := range map[string]bool{"v2.2.0": true, "v2.3.0": false} {
			typed := fake.NewSimpleClientset(skipAreaPod("ai-inference", "ai-inference", "ai-inference:"+running, corev1.PodRunning))
			st := &State{Instance: "i", ValuesOverlay: map[string]interface{}{value: map[string]interface{}{"enabled": true}}}
			err := precheckSwitchReleases(t.Context(), typed, st)
			if (err != nil) != refused || (refused && !strings.Contains(err.Error(), value+".enabled needs every pod at v2.3.0")) {
				t.Errorf("%s with pods at %s: got %v, want refused=%v", value, running, err, refused)
			}
		}
	}
}
