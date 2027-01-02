// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func liveAveragesOverlay(on bool) map[string]interface{} {
	return map[string]interface{}{"liveAveragesPreview": map[string]interface{}{"enabled": on}}
}

func TestLiveAveragesNeedEveryPodAtV22(t *testing.T) {
	const old, now = "v2.1.3", "v2.2.0"
	for name, tc := range map[string]struct {
		on      bool
		pods    []string
		refusal string
	}{
		"every pod new":            {true, []string{now, now}, ""},
		"a later release":          {true, []string{"v2.3.1", now}, ""},
		"one old pod":              {true, []string{now, old}, "one still runs v2.1.3"},
		"one old pod, off":         {false, []string{now, old}, ""},
		"one old beside a local":   {true, []string{"dev", old}, "one still runs v2.1.3"},
		"only local builds":        {true, []string{"dev", "dev"}, ""},
		"nothing running to judge": {true, nil, "could not be read"},
	} {
		t.Run(name, func(t *testing.T) {
			typed := fake.NewSimpleClientset()
			for i, tag := range tc.pods {
				area := []string{"device-management", "event-management"}[i]
				if err := typed.Tracker().Add(skipAreaPod(area, area, "ghcr.io/devicechain-io/"+area+":"+tag, corev1.PodRunning)); err != nil {
					t.Fatal(err)
				}
			}
			// The declaration already names the new release, as it does after a rollout that stopped.
			st := &State{Instance: "i", FromImageVersion: now, ImageVersion: now, ValuesOverlay: liveAveragesOverlay(tc.on)}
			err := precheckSwitchReleases(t.Context(), typed, st)
			if tc.refusal == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.refusal) || !strings.Contains(err.Error(), "Nothing has been changed") {
				t.Fatalf("got %v, want a refusal saying %q", err, tc.refusal)
			}
			for _, a := range typed.Actions() {
				if a.GetVerb() != "list" {
					t.Errorf("the check did more than read: %v", a)
				}
			}
		})
	}
}

func TestIncidentReplayNeedsEveryPodAtV25(t *testing.T) {
	values, err := LoadValuesOverlay([]string{writeOverlayFile(t, "incident.yaml", "incidentReplayPreview:\n  enabled: true\n")})
	if err != nil {
		t.Fatal(err)
	}
	st := &State{Instance: "i", FromImageVersion: "v2.5.0", ImageVersion: "v2.5.0", ValuesOverlay: values}
	for _, tag := range []string{"v2.4.9", "v2.5.0"} {
		typed := fake.NewSimpleClientset(
			skipAreaPod("device-management", "device-management", "device-management:"+tag, corev1.PodRunning),
			skipAreaPod("event-management", "event-management", "event-management:v2.5.0", corev1.PodRunning))
		err := precheckSwitchReleases(t.Context(), typed, st)
		if tag == "v2.4.9" {
			if err == nil || !strings.Contains(err.Error(), "incidentReplayPreview.enabled needs every pod at v2.5.0") {
				t.Fatalf("expected refusal for an old pod, got %v", err)
			}
		} else if err != nil {
			t.Fatal(err)
		}
	}
}

func TestSwitchReleases(t *testing.T) {
	const nested = "functionalAreas.user-management.samlPreview"
	original := switchReleases
	t.Cleanup(func() { switchReleases = original })
	switchReleases = append(slices.Clone(original), switchRelease{nested, "v2.3.0"})

	for _, tc := range []struct {
		name     string
		averages bool
		preview  bool
		running  string
		want     []string
	}{
		{"both refused", true, true, "v2.1.3", []string{liveAveragesValue, "v2.2.0", nested, "v2.3.0"}},
		{"only later switch refused", true, true, "v2.2.0", []string{nested, "v2.3.0"}},
		{"nested switch alone", false, true, "v2.2.0", []string{nested, "v2.3.0"}},
		{"both supported", true, true, "v2.3.0", nil},
		{"unreadable", true, true, "", []string{liveAveragesValue, nested, "could not be read"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			typed := fake.NewSimpleClientset()
			if tc.running != "" {
				pod := skipAreaPod("area", "area", "area:"+tc.running, corev1.PodRunning)
				if err := typed.Tracker().Add(pod); err != nil {
					t.Fatal(err)
				}
			}
			values := liveAveragesOverlay(tc.averages)
			values["functionalAreas"] = map[string]any{"user-management": map[string]any{"samlPreview": tc.preview}}
			err := precheckSwitchReleases(t.Context(), typed, &State{Instance: "i", ValuesOverlay: values})
			if actions := typed.Actions(); len(actions) != 1 || actions[0].GetVerb() != "list" {
				t.Fatalf("want one pod list, got %v", actions)
			}
			if tc.want == nil {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil {
				t.Fatal("expected upgrade refusal")
			}
			for _, part := range tc.want {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("missing %q in %v", part, err)
				}
			}
			if tc.running == "v2.2.0" && strings.Contains(err.Error(), liveAveragesValue) {
				t.Errorf("refused supported switch: %v", err)
			}
		})
	}
}

func TestSwitchReleasesOffSkipCluster(t *testing.T) {
	for _, value := range []any{nil, false, "true", 1} {
		typed := fake.NewSimpleClientset()
		values := map[string]any{"liveAveragesPreview": map[string]any{"enabled": value}}
		if err := precheckSwitchReleases(t.Context(), typed, &State{ValuesOverlay: values}); err != nil {
			t.Fatal(err)
		}
		if actions := typed.Actions(); len(actions) != 0 {
			t.Errorf("enabled=%#v made cluster requests: %v", value, actions)
		}
	}
}

// Upgrade needs a cluster, so the place of the call is pinned: before the declaration is written.
func TestLiveAveragesAreCheckedBeforeTheDeclarationIsWritten(t *testing.T) {
	raw, err := os.ReadFile("upgrade.go")
	if err != nil {
		t.Fatal(err)
	}
	check := strings.Index(string(raw), "precheckSwitchReleases(ctx, typed, st)")
	write := strings.Index(string(raw), "recordUpgradedVersion(ctx, dyn, opts.Instance, st)")
	if check < 0 || write < 0 || check > write {
		t.Fatalf("precheckSwitchReleases at %d, recordUpgradedVersion at %d", check, write)
	}
}

func TestIncidentReplayChartDefaultOff(t *testing.T) {
	const key = "DC_INCIDENT_REPLAY_PREVIEW"
	st := automationChartState(t, "full")
	for _, enabled := range []bool{false, true} {
		if enabled {
			st.ValuesOverlay = map[string]any{"incidentReplayPreview": map[string]any{"enabled": true}}
		}
		found := false
		for _, d := range renderChartDocs(t, shippedChart(t), authoringValues(st)) {
			if d["kind"] != "Deployment" {
				continue
			}
			if value, set := containerEnv(d)[key]; set {
				name := d["metadata"].(map[string]any)["name"]
				if !enabled || name != "device-management" || fmt.Sprint(value) != "true" {
					t.Fatalf("enabled=%t: %v got %s=%v", enabled, name, key, value)
				}
				found = true
			}
		}
		if found != enabled {
			t.Fatalf("enabled=%t, found=%t", enabled, found)
		}
	}
	st.ValuesOverlay = map[string]any{"functionalAreas": map[string]any{"device-management": map[string]any{
		"extraEnv": []any{map[string]any{"name": key, "value": "true"}}}}}
	if _, err := memoizedClientSideRender(t.Context(), shippedChart(t), authoringValues(st)); err == nil ||
		!strings.Contains(err.Error(), "Use incidentReplayPreview.enabled") {
		t.Fatalf("extraEnv bypass: %v", err)
	}
}

func TestLiveAveragesValueReachesItsTwoAreas(t *testing.T) {
	const key = "DC_LIVE_AVERAGES_PREVIEW"
	st := automationChartState(t, "full")
	reached := func() (names []string) {
		for _, d := range renderChartDocs(t, shippedChart(t), authoringValues(st)) {
			if d["kind"] != "Deployment" {
				continue
			}
			if value, set := containerEnv(d)[key]; set {
				names = append(names, d["metadata"].(map[string]interface{})["name"].(string)+"="+fmt.Sprint(value))
			}
		}
		return names
	}
	if got := reached(); len(got) != 0 {
		t.Fatalf("on by default: %v", got)
	}
	st.ValuesOverlay = liveAveragesOverlay(true)
	got := reached()
	slices.Sort(got)
	if !slices.Equal(got, []string{"device-management=true", "event-processing=true"}) {
		t.Fatalf("switched on, it reached %v", got)
	}
	st.ValuesOverlay = map[string]interface{}{"functionalAreas": map[string]interface{}{"device-management": map[string]interface{}{
		"extraEnv": []interface{}{map[string]interface{}{"name": key, "value": "true"}}}}}
	if _, err := memoizedClientSideRender(t.Context(), shippedChart(t), authoringValues(st)); err == nil ||
		!strings.Contains(err.Error(), "Use liveAveragesPreview.enabled") {
		t.Fatalf("extraEnv may set the switch behind dcctl's back: %v", err)
	}
	for value, ok := range map[string]bool{"true": true, "false": true, "'yes'": false} {
		_, err := LoadValuesOverlay([]string{writeOverlayFile(t, "averages.yaml", "liveAveragesPreview:\n  enabled: "+value+"\n")})
		if (err == nil) != ok {
			t.Errorf("enabled=%s: %v", value, err)
		}
	}
}
