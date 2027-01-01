// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package assets

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/yaml"
)

// rootKeyUse matches the calls through which a service reads the instance root key: decoding it
// directly, or constructing the secret store that wraps its data keys under it.
var rootKeyUse = regexp.MustCompile(`\bDecodedRootKey\(|\bsecrets\.New(FromConfig)?\(`)

// rootKeyConsumers returns every functional area whose service source reads the root key.
func rootKeyConsumers(t *testing.T) []string {
	t.Helper()
	services := filepath.Join("..", "backend", "services")
	entries, err := os.ReadDir(services)
	if err != nil {
		t.Fatalf("cannot read the service sources at %s: %v", services, err)
	}
	var found []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		area := entry.Name()
		err := filepath.WalkDir(filepath.Join(services, area), func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
				return nil
			}
			src, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			if rootKeyUse.Match(src) {
				found = append(found, area)
				return fs.SkipAll
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return found
}

// TestRootKeyConsumersAreMounted ties the chart's root-key areas to the code. A service that reads
// the root key but is not in devicechain.areasUsingRootKey gets the key-free document and no
// key file, and refuses to start the moment its code path runs: dashboard-management shipped
// that way with share links, and crash-looped as soon as a tenant was configured.
// TestRootKeyMounts checks rootKeyAreaExpectations against the rendered chart; this checks the
// same table against the source, in both directions.
func TestRootKeyConsumersAreMounted(t *testing.T) {
	consumers := rootKeyConsumers(t)
	if !slices.Contains(consumers, "user-management") {
		t.Fatalf("the scan found %v, which lacks user-management, the area that seals the signing key: the pattern no longer finds root-key use", consumers)
	}
	for _, area := range consumers {
		if area == "event-management" {
			continue // Only while Parquet export is on: TestParquetExportPodOnly checks both renders.
		}
		if !rootKeyAreaExpectations[area] {
			t.Errorf("%s reads the instance root key, but the chart does not mount it there: add it to devicechain.areasUsingRootKey and rootKeyAreaExpectations", area)
		}
	}
	for area, wantsKey := range rootKeyAreaExpectations {
		if wantsKey && !slices.Contains(consumers, area) {
			t.Errorf("the chart mounts the root key into %s, whose source never reads it: remove it from devicechain.areasUsingRootKey, or extend rootKeyUse if it reads the key another way", area)
		}
	}
}

// TestShareLinksGetRootKey renders the default profile with share links on, the configuration
// that crash-looped dashboard-management: its pod must mount the dedicated key and the document
// that carries it, alongside the tenant list.
func TestShareLinksGetRootKey(t *testing.T) {
	raw, err := renderRootKeyChart(t, `
instance:
  config:
    infrastructure:
      secrets: {rootKey: `+rootKeyFixture+`}
functionalAreas:
  dashboard-management:
    shareLinks:
      tenants: [acme]
`)
	if err != nil {
		t.Fatal(err)
	}
	decoder := yaml.NewYAMLOrJSONDecoder(strings.NewReader(raw), 4096)
	for {
		var obj rootKeyChartObject
		if err := decoder.Decode(&obj); err != nil {
			t.Fatalf("no dashboard-management Deployment rendered: %v", err)
		}
		if obj.Kind != "Deployment" || obj.Metadata.Labels["devicechain.io/functional-area"] != "dashboard-management" {
			continue
		}
		pod := obj.Spec.Template.Spec
		if !slices.ContainsFunc(pod.Containers[0].Env, func(e corev1.EnvVar) bool {
			return e.Name == "DC_DASHBOARD_SHARE_LINK_TENANTS" && e.Value == "acme"
		}) {
			t.Fatal("share links are not configured on dashboard-management")
		}
		if !hasInstanceConfig(pod, "dashboard-management", true) {
			t.Error("dashboard-management does not mount the instance document that carries the root key")
		}
		if err := checkRootKeyPod(pod, true); err != nil {
			t.Errorf("dashboard-management with share links: %v", err)
		}
		return
	}
}
