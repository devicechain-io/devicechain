// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package assets

import (
	"io"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/util/yaml"
)

func TestParquetExportPodOnly(t *testing.T) {
	base, err := renderRootKeyChart(t, rootKeyMountValues)
	if err != nil {
		t.Fatal(err)
	}
	const area = "\nfunctionalAreas:\n  event-management:\n    parquetExport:\n      hosts: [store.example, store.example:9443]\n"
	off, err := renderRootKeyChart(t, rootKeyMountValues+area+"      enabled: false\n")
	if err != nil || off != base || strings.Contains(base, "DC_PARQUET_EXPORT") {
		t.Fatalf("disabled export changed the default render or projected an environment variable: %v", err)
	}
	on, err := renderRootKeyChart(t, rootKeyMountValues+area+"      enabled: true\n")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(on, "DC_PARQUET_EXPORT") != 2 || strings.Count(on, "store.example") != 2 || strings.Contains(on, "parquetExport") {
		t.Fatal("export settings missing, repeated or in shared configuration")
	}
	decoder := yaml.NewYAMLOrJSONDecoder(strings.NewReader(on), 4096)
	seen := false
	for {
		var obj rootKeyChartObject
		if err := decoder.Decode(&obj); err == io.EOF {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		if obj.Kind != "Deployment" {
			continue
		}
		area := obj.Metadata.Labels["devicechain.io/functional-area"]
		pod := obj.Spec.Template.Spec
		want := rootKeyAreaExpectations[area] || area == "event-management"
		if err := checkRootKeyPod(pod, want); err != nil {
			t.Errorf("%s: %v", area, err)
		}
		if area == "event-management" {
			seen = true
			if !hasInstanceConfig(pod, area, true) {
				t.Error("export lacks the instance document carrying the root key")
			}
			env := map[string]string{}
			for _, entry := range pod.Containers[0].Env {
				env[entry.Name] = entry.Value
			}
			if env["DC_PARQUET_EXPORT"] != "true" || env["DC_PARQUET_EXPORT_HOSTS"] != "store.example,store.example:9443" {
				t.Error("export settings missing on event-management")
			}
		}
	}
	if !seen {
		t.Fatal("missing event-management Deployment")
	}
}

func TestParquetSchemaScope(t *testing.T) {
	for _, area := range []string{"device-management", "event-sources"} {
		body := "\nfunctionalAreas:\n  event-management: null\n  " + area + ":\n    parquetExport: {enabled: false}\n"
		if _, err := renderRootKeyChart(t, rootKeyMountValues+body); err == nil || !strings.Contains(err.Error(), "parquetExport") {
			t.Errorf("expected chart to refuse parquetExport on %s, got %v", area, err)
		}
	}
	body := "\nfunctionalAreas:\n  event-management:\n    parquetExport: {other: true}\n"
	if _, err := renderRootKeyChart(t, rootKeyMountValues+body); err == nil || !strings.Contains(err.Error(), "other") {
		t.Errorf("expected chart to refuse an unknown parquetExport key, got %v", err)
	}
}

func TestParquetRefusesExtraEnv(t *testing.T) {
	for name, key := range map[string]string{"DC_PARQUET_EXPORT": "enabled", "DC_PARQUET_EXPORT_HOSTS": "hosts"} {
		body := "\nfunctionalAreas:\n  event-management:\n    extraEnv: [{name: " + name + ", value: 'true'}]\n"
		if _, err := renderRootKeyChart(t, rootKeyMountValues+body); err == nil || !strings.Contains(err.Error(), "functionalAreas.event-management.parquetExport."+key) {
			t.Errorf("expected %s refusal naming the typed value, got %v", name, err)
		}
	}
}
