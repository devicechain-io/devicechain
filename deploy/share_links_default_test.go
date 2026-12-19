// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package assets

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/util/yaml"
)

// Public dashboard share links are generally available but stay off until an operator names a
// tenant. The chart default must therefore be an empty allowlist.
func TestShareLinksAreOffByDefault(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("helm", "devicechain", "values.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var values struct {
		FunctionalAreas map[string]struct {
			ShareLinks *struct {
				Tenants []string `json:"tenants"`
			} `json:"shareLinks"`
		} `json:"functionalAreas"`
	}
	if err := yaml.NewYAMLOrJSONDecoder(strings.NewReader(string(raw)), 4096).Decode(&values); err != nil {
		t.Fatal(err)
	}
	dashboards, ok := values.FunctionalAreas["dashboard-management"]
	if !ok || dashboards.ShareLinks == nil {
		t.Fatal("values.yaml does not declare functionalAreas.dashboard-management.shareLinks")
	}
	if got := dashboards.ShareLinks.Tenants; len(got) != 0 {
		t.Fatalf("share links default to tenants %v; they must default to none", got)
	}
}
