// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes/fake"
)

const sbomValues = "functionalAreas:\n  update-management:\n    sbomPreview: "

func TestSBOMPreviewNeedsEveryPodAtV24(t *testing.T) {
	for _, tc := range []struct {
		name, enabled, oldest, other string
		refuse                       bool
	}{
		{"first upgrade", "true", "v2.3.0", "v2.3.0", true},
		{"one old pod", "true", "v2.3.4", "v2.4.0", true},
		{"off during upgrade", "false", "v2.3.4", "v2.4.0", false},
		{"separate opt-in", "true", "v2.4.0", "v2.4.0", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := sbomValues + "{enabled: " + tc.enabled + ", tenants: [north, south]}\n"
			values, err := LoadValuesOverlay([]string{writeOverlayFile(t, "preview.yaml", body)})
			if err != nil {
				t.Fatal(err)
			}
			const image = "example/update-management:"
			typed := fake.NewSimpleClientset(
				skipAreaPod("oldest", "update-management", image+tc.oldest, corev1.PodRunning),
				skipAreaPod("other", "update-management", image+tc.other, corev1.PodRunning),
			)
			st := &State{Instance: "i", ImageVersion: "v2.4.0", ValuesOverlay: values}
			err = precheckSwitchReleases(t.Context(), typed, st)
			if tc.refuse {
				if err == nil || !strings.Contains(err.Error(), "functionalAreas.update-management.sbomPreview.enabled needs every pod at v2.4.0") {
					t.Fatalf("expected refusal while %s runs, got %v", tc.oldest, err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSBOMPreviewOverlayRefusesInvalidSettings(t *testing.T) {
	for _, setting := range []string{
		"{enabled: 'true'}", "{tenants: north}", "{tenants: [42]}",
		"{tenants: ['*']}", "{tenants: ['north,south']}", "{unknown: true}",
	} {
		if _, err := LoadValuesOverlay([]string{writeOverlayFile(t, "bad.yaml", sbomValues+setting+"\n")}); err == nil {
			t.Errorf("accepted %s", setting)
		}
	}
}

func TestSBOMPreviewDeployment(t *testing.T) {
	t.Parallel()
	const enabled = "DC_SBOM_PREVIEW_ENABLED"
	const tenants = "DC_SBOM_PREVIEW_TENANTS"
	area := map[string]interface{}{}
	values := map[string]interface{}{"functionalAreas": map[string]interface{}{"update-management": area}}
	off, err := renderChart(t, values)
	if err != nil || strings.Contains(off, "DC_SBOM_PREVIEW_") {
		t.Fatalf("expected Preview off by default, render error %v", err)
	}
	area["sbomPreview"] = map[string]interface{}{"enabled": true, "tenants": []interface{}{"north", "south"}}
	on, err := renderChart(t, values)
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{enabled: "true;", tenants: "north,south;"} {
		got := switchEnv(t, on, key)
		if len(got) != 1 || got["update-management"] != want {
			t.Errorf("%s reached %v", key, got)
		}
		area["extraEnv"] = []interface{}{map[string]interface{}{"name": key, "value": "true"}}
		if _, err := renderChart(t, values); err == nil || !strings.Contains(err.Error(), "sbomPreview") {
			t.Errorf("expected extraEnv refusal for %s, got %v", key, err)
		}
	}
}
