// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes/fake"
)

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

func TestAssistantSwitchesNeedEveryPodAtV23(t *testing.T) {
	for _, value := range []string{"consoleAssistantPreview", "consoleAssistantProposalsPreview"} {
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
