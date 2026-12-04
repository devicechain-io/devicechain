// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package sim

import "testing"

func TestHarborpulseShadowDocuments(t *testing.T) {
	for _, tc := range []struct {
		name, area, doc string
		vars            map[string]any
	}{
		{"ready", "automation", queryShadowReady, nil},
		{"create", "automation", createShadowIntent, map[string]any{"r": map[string]any{
			"token": HarborpulseIntentToken, "name": "East Quay dim pin", "spec": "{}",
		}}},
		{"publish", "automation", publishShadowIntent, map[string]any{"t": HarborpulseIntentToken, "d": "digest"}},
		{"lifecycle", "automation", readShadowLifecycle, map[string]any{"t": HarborpulseIntentToken}},
		{"desired dim", "device-management", writeShadowDim, map[string]any{"r": map[string]any{
			"entityType": "device", "entity": HarborpulseIntentLamp, "scope": "SHARED",
			"attrKey": HarborpulseIntentDim, "valueType": "LONG", "value": HarborpulseIntentDrift,
		}}},
		{"planted post", "device-management", postShadowPlan, map[string]any{"r": map[string]any{
			"token": "hp-shadow-post-control", "name": "Harborpulse planted plan post", "kind": "config.set",
			"configSet":    map[string]any{"key": HarborpulseIntentDim, "value": HarborpulseIntentPin, "valueType": "LONG"},
			"deviceTokens": []string{HarborpulseIntentLamp},
		}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if errs := servedSchema(t, tc.area).ValidateWithVariables(tc.doc, tc.vars); len(errs) != 0 {
				t.Fatalf("%s tenant schema refused %s: %v", tc.area, tc.doc, errs)
			}
		})
	}
}
