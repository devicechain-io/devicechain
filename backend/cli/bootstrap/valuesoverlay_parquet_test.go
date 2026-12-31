// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"maps"
	"strings"
	"testing"
)

func TestParquetOverlay(t *testing.T) {
	t.Parallel()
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
	manifest := renderFor(t, st)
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
