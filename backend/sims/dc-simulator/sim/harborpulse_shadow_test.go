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
		{"pre-hold batch", "command-delivery", enqueueHoldBatch, map[string]any{"r": map[string]any{
			"token": HarborpulseHoldBatch, "name": HarborpulseSetDimKey, "payload": `{"level_pct":35}`,
			"deviceTokens": []string{HarborpulseHoldPullLamp}, "allowPartial": false, "expiresAt": "2027-01-01T00:00:00Z",
		}}},
		{"pre-hold command", "command-delivery", readHoldBatch, map[string]any{"c": map[string]any{
			"pageNumber": 1, "pageSize": 2, "batchToken": HarborpulseHoldBatch,
		}}},
		{"place hold", "device-management", placeRigHold, map[string]any{"r": map[string]any{
			"scope": map[string]any{"kind": "DEVICE", "token": HarborpulseIntentLamp}, "points": []any{map[string]any{"kind": "ALL"}},
			"reason": "rehearsal", "expiresAt": "2027-01-01T00:00:00Z",
		}}},
		{"held bulk create", "device-management", createHeldBulk, map[string]any{"r": map[string]any{
			"token": HarborpulseHoldBulk, "name": "East Quay held bulk change", "kind": "config.set",
			"configSet":    map[string]any{"key": HarborpulseIntentDim, "value": HarborpulseHoldBulkDim, "valueType": "LONG"},
			"deviceTokens": []string{HarborpulseIntentLamp},
		}}},
		{"held bulk start", "device-management", startHeldBulk, map[string]any{"t": HarborpulseHoldBulk, "d": "digest"}},
		{"held bulk read", "device-management", readHeldBulk, map[string]any{"t": HarborpulseHoldBulk}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if errs := servedSchema(t, tc.area).ValidateWithVariables(tc.doc, tc.vars); len(errs) != 0 {
				t.Fatalf("%s tenant schema refused %s: %v", tc.area, tc.doc, errs)
			}
		})
	}
}
