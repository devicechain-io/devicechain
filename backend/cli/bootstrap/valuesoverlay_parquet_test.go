// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"maps"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes/fake"
)

func parquetExportState(t *testing.T) *State {
	t.Helper()
	overlay, err := LoadValuesOverlay([]string{writeOverlayFile(t, "export.yaml", `
functionalAreas:
  event-management:
    parquetExport:
      enabled: true
      hosts: [storage.example, storage.example:9443]
`)})
	if err != nil {
		t.Fatal(err)
	}
	st := compactState(false)
	st.ValuesOverlay = overlay
	return st
}

func TestReplayParquetChartProjection(t *testing.T) {
	st := parquetExportState(t)
	d := renderedDeployment(t, renderFor(t, st), "event-management")
	canonical := instanceConfigSecretName(st.Instance)
	if name, problem := instanceConfigProjection(d.Name, canonical, d.Spec.Template.Spec); problem != "" || name != canonical {
		t.Fatalf("export projection: got Secret %q, want %q, problem %q", name, canonical, problem)
	}
}

func TestParquetOverlay(t *testing.T) {
	t.Parallel()
	manifest := renderFor(t, parquetExportState(t))
	for name, value := range map[string]string{
		"DC_PARQUET_EXPORT":       "true",
		"DC_PARQUET_EXPORT_HOSTS": "storage.example,storage.example:9443",
	} {
		if got := switchEnv(t, manifest, name); !maps.Equal(got, map[string]string{"event-management": value + ";"}) {
			t.Errorf("%s reached %v", name, got)
		}
	}
}

func TestParquetOverlayOnlyEventManagement(t *testing.T) {
	for _, area := range []string{"device-management", "event-sources"} {
		for _, leaf := range []string{"enabled", "hosts"} {
			path := "functionalAreas." + area + ".parquetExport." + leaf
			if refuseOverlayKey(splitPath(path)) == "" {
				t.Errorf("dcctl admits %s", path)
			}
		}
		body := "functionalAreas:\n  " + area + ":\n    parquetExport: {enabled: true, hosts: [storage.example]}\n"
		if _, err := LoadValuesOverlay([]string{writeOverlayFile(t, "wrong.yaml", body)}); err == nil {
			t.Errorf("accepted parquetExport on %s", area)
		}
	}
}

func TestParquetValuesSchema(t *testing.T) {
	for _, setting := range []string{
		"parquetExport: {enabled: true}", "parquetExport: {enabled: true, hosts: []}",
		"parquetExport: {enabled: 'true'}", "parquetExport: {hosts: storage.example}",
		"parquetExport: {hosts: [42]}",
		"config: {parquetExportEnabled: true}", "config: {parquetExport: {enabled: true}}",
	} {
		body := "functionalAreas:\n  event-management:\n    " + setting + "\n"
		if _, err := LoadValuesOverlay([]string{writeOverlayFile(t, "invalid.yaml", body)}); err == nil || !strings.Contains(err.Error(), "chart's values schema") {
			t.Errorf("expected schema refusal for %s, got %v", setting, err)
		}
	}
	for _, host := range []string{"", "https://store", "store/path", "*.example", "user@host", "one,two", "bad host", "host:0", "host:65536", "host:abc"} {
		body := "functionalAreas:\n  event-management:\n    parquetExport: {hosts: ['" + host + "']}\n"
		if _, err := LoadValuesOverlay([]string{writeOverlayFile(t, "host.yaml", body)}); err == nil || !strings.Contains(err.Error(), "chart's values schema") {
			t.Errorf("expected schema refusal for %q, got %v", host, err)
		}
	}
}

func TestParquetExportNeedsEveryPodAtV23(t *testing.T) {
	for running, refused := range map[string]bool{"v2.2.0": true, "v2.3.0": false} {
		typed := fake.NewSimpleClientset(skipAreaPod("event-management", "event-management", "event-management:"+running, corev1.PodRunning))
		st := &State{Instance: "i", ValuesOverlay: parquetExportState(t).ValuesOverlay}
		err := precheckSwitchReleases(t.Context(), typed, st)
		if (err != nil) != refused || (refused && !strings.Contains(err.Error(), "one still runs v2.2.0")) {
			t.Errorf("pods at %s: got %v, want refused=%v", running, err, refused)
		}
	}
}
