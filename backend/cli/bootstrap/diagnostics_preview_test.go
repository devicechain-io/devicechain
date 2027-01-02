// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes/fake"
)

var diagnosticSettings = map[string]string{
	"crashFiles":    "DC_DIAGNOSTICS_CRASH_FILES",
	"requestedLogs": "DC_DIAGNOSTICS_REQUESTED_LOGS",
}

func TestDiagnosticsSwitchReleases(t *testing.T) {
	for key := range diagnosticSettings {
		t.Run(key, func(t *testing.T) {
			old := skipAreaPod("old", "user-management", "user-management:v2.3.0", corev1.PodRunning)
			current := skipAreaPod("new", "device-management", "device-management:v2.4.0", corev1.PodRunning)
			mixed := fake.NewSimpleClientset(old, current)
			st := &State{Instance: "i", ImageVersion: "v2.4.0"}
			if err := precheckSwitchReleases(t.Context(), mixed, st); err != nil {
				t.Fatalf("upgrade with defaults: %v", err)
			}
			// A stopped rollout already recorded v2.4.0. The old pod still counts.
			st.FromImageVersion = "v2.4.0"
			st.ValuesOverlay = map[string]any{"diagnosticsPreview": map[string]any{key: true}}
			err := precheckSwitchReleases(t.Context(), mixed, st)
			if err == nil || !strings.Contains(err.Error(), "diagnosticsPreview."+key+" needs every pod at v2.4.0") ||
				!strings.Contains(err.Error(), "one still runs v2.3.0") {
				t.Fatalf("expected refusal during overlap, got %v", err)
			}
			converged := fake.NewSimpleClientset(current, skipAreaPod("identity", "user-management", "user-management:v2.4.0", corev1.PodRunning))
			if err := precheckSwitchReleases(t.Context(), converged, st); err != nil {
				t.Fatalf("second upgrade: %v", err)
			}
		})
	}
}

func TestDiagnosticsOperatorValues(t *testing.T) {
	for key, env := range diagnosticSettings {
		for _, value := range []any{true, false, "true", 1} {
			err := ValidateValuesOverlay(map[string]any{"diagnosticsPreview": map[string]any{key: value}})
			if _, valid := value.(bool); (err == nil) != valid {
				t.Errorf("%s=%#v: %v", key, value, err)
			}
		}
		_, err := renderChart(t, areaOverride("user-management", map[string]any{
			"extraEnv": []any{map[string]any{"name": env, "value": "true"}},
		})())
		if err == nil || !strings.Contains(err.Error(), "diagnosticsPreview") {
			t.Errorf("extraEnv override of %s: %v", env, err)
		}
	}
	if err := ValidateValuesOverlay(map[string]any{"diagnosticsPreview": map[string]any{"unknown": true}}); err == nil {
		t.Error("accepted an unknown diagnostics switch")
	}
}

func TestDiagnosticsPodSwitches(t *testing.T) {
	st := automationChartState(t, "full")
	for _, key := range []string{"", "crashFiles", "requestedLogs"} {
		st.ValuesOverlay = nil
		if key != "" {
			st.ValuesOverlay = map[string]any{"diagnosticsPreview": map[string]any{key: true}}
		}
		manifest, err := renderChartClientSide(t.Context(), shippedChart(t), authoringValues(st))
		if err != nil {
			t.Fatal(err)
		}
		for setting, env := range diagnosticSettings {
			var want map[string]string
			if key == setting {
				want = map[string]string{"device-management": "true;", "user-management": "true;"}
			}
			if got := switchEnv(t, manifest, env); !maps.Equal(got, want) {
				t.Errorf("enabled %q: %s reached %v, want %v", key, env, got, want)
			}
		}
	}
}

// Old replicas can restart against the same instance Secret and area ConfigMap.
// Exercise the frozen key sets with the defaults and with both switches enabled.
func TestDiagnosticsPreserveOldPodConfig(t *testing.T) {
	ch := shippedChart(t)
	instance := loadV130ConfigSnapshot(t)
	areas := loadV130AreaConfigSnapshot(t)
	check := func(name string, raw []byte, snapshot v130ConfigSnapshot) {
		t.Helper()
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if unknown := unknownV130ConfigPaths(doc, snapshot.Tree, snapshot.Retired, ""); len(unknown) > 0 {
			t.Errorf("old pod refuses %s keys %v", name, unknown)
		}
	}
	for _, enabled := range []bool{false, true} {
		values := inlineValues()
		if enabled {
			values["diagnosticsPreview"] = map[string]any{"crashFiles": true, "requestedLogs": true}
		}
		raw, err := composeInstanceConfig(t.Context(), ch, values)
		if err != nil {
			t.Fatal(err)
		}
		check("instance", raw, instance)
		for area, doc := range renderAreaConfigDocuments(t, ch, values) {
			if snapshot, ok := areas[area]; ok {
				check(area, doc, snapshot)
			}
		}
	}
}
