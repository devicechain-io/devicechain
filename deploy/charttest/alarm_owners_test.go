// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package charttest

import "testing"

func TestAlarmOwnersPreviewBothServices(t *testing.T) {
	const base = "instance:\n  config:\n    infrastructure:\n      secrets:\n        rootKey: " + rootKeyFixture + "\n"
	for _, setting := range []string{"", "alarmOwnersPreview:\n  enabled: true\n"} {
		_, pods := censusRender(t, base+setting)
		for _, area := range []string{"device-management", "user-management"} {
			if _, ok := pods[area]; !ok {
				t.Fatalf("missing %s", area)
			}
		}
		for area, pod := range pods {
			want := setting != "" && (area == "device-management" || area == "user-management")
			found := false
			for _, env := range pod.Containers[0].Env {
				if env.Name == "DC_ALARM_OWNERS_PREVIEW" {
					if found || env.Value != "true" {
						t.Errorf("unexpected switch in %s", area)
					}
					found = true
				}
			}
			if found != want {
				t.Errorf("%s preview present=%v, want %v", area, found, want)
			}
		}
	}
}
