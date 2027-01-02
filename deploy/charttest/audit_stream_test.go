// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package charttest

import (
	"strings"
	"testing"
)

func TestAuditStreamChartOffAndOn(t *testing.T) {
	const base = "instance:\n  config:\n    infrastructure:\n      secrets:\n        rootKey: " + rootKeyFixture + "\n"
	const key = "DC_AUDIT_STREAM_PREVIEW"
	for value, overlay := range map[string]string{
		"":     "",
		"off":  "auditStreamPreview:\n  enabled: false\n",
		"true": "auditStreamPreview:\n  enabled: true\n",
	} {
		_, pods := censusRender(t, base+overlay)
		if _, ok := pods["user-management"]; !ok {
			t.Fatal("missing user-management")
		}
		for area, pod := range pods {
			found := false
			for _, env := range pod.Containers[0].Env {
				if env.Name == key {
					if found || env.Value != "true" || env.ValueFrom != nil {
						t.Fatalf("invalid or duplicate %s in %s", key, area)
					}
					found = true
				}
			}
			if found != (value == "true" && area == "user-management") {
				t.Errorf("setting %q, %s has switch = %v", value, area, found)
			}
		}
	}
	for _, overlay := range []string{
		"auditStreamPreview:\n  enabled: 'true'\n",
		"functionalAreas:\n  user-management:\n    extraEnv:\n      - name: " + key + "\n        value: 'true'\n",
	} {
		if _, err := renderWithRootKeyLookup(t, base+overlay, nil); err == nil || !strings.Contains(err.Error(), "auditStreamPreview") {
			t.Fatalf("invalid switch accepted or wrong error: %v", err)
		}
	}
}
