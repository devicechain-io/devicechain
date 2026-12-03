// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import "testing"

func TestMQTT5PreviewServesOnlyWhenEnabled(t *testing.T) {
	for _, tc := range []struct {
		name, enabled, public, seed string
		wantCall, wantError         bool
	}{
		{name: "legacy pod"},
		{name: "disabled even with keys", enabled: "false", public: "frontend public", seed: "responder seed"},
		{name: "enabled", enabled: "true", public: "frontend public", seed: "responder seed", wantCall: true},
		{name: "missing responder seed", enabled: "true", public: "frontend public", wantError: true},
		{name: "missing frontend key", enabled: "true", seed: "responder seed", wantError: true},
		{name: "bad boolean", enabled: "sometimes", wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := map[string]string{"DC_MQTT5_PREVIEW_ENABLED": tc.enabled, "DC_MQTT5_FRONTEND_XKEY_PUBLIC": tc.public}
			called := false
			err := serveMQTT5Preview(func(key string) string { return env[key] }, tc.seed, func(seed, public string) error {
				called = true
				if seed != tc.seed || public != tc.public {
					t.Fatal("startup passed unexpected key material")
				}
				return nil
			})
			if called != tc.wantCall || (err != nil) != tc.wantError {
				t.Fatalf("served = %v, error = %v, want served = %v, error = %v", called, err, tc.wantCall, tc.wantError)
			}
		})
	}
}
