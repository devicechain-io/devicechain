// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import "testing"

func TestFreshBootstrapOverlayRendersWithAutomation(t *testing.T) {
	for _, tc := range []struct {
		name, profile string
		enableAreas   []string
	}{
		{name: "default_plus_automation", profile: "default", enableAreas: []string{"automation"}},
		{name: "full", profile: "full"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			areas, err := ResolveEnabledAreas(tc.profile, tc.enableAreas)
			if err != nil {
				t.Fatal(err)
			}
			overlay, err := LoadValuesOverlay([]string{writeOverlayFile(t, "values.yaml", "replicas: 1\n")})
			if err != nil {
				t.Fatal(err)
			}
			st := &State{
				Instance:      "dctest",
				Profile:       tc.profile,
				EnableAreas:   tc.enableAreas,
				EnabledAreas:  areas,
				ValuesOverlay: overlay,
			}
			if err := precheckValuesOverlay(t.Context(), st); err != nil {
				t.Fatalf("fresh bootstrap overlay precheck: %v", err)
			}
		})
	}
}

func TestFreshBootstrapFilesystemStoreRendersWithAutomation(t *testing.T) {
	extra := []string{"automation"}
	areas, err := ResolveEnabledAreas("default", extra)
	if err != nil {
		t.Fatal(err)
	}
	// An external cluster with a ReadWriteOnce store needs the mount precheck.
	st := &State{
		Instance:     "dc-os",
		Profile:      "default",
		EnableAreas:  extra,
		EnabledAreas: areas,
		ObjectStore:  fsStore0(),
	}
	if err := precheckObjectStore(t.Context(), st); err != nil {
		t.Fatalf("fresh bootstrap filesystem store precheck: %v", err)
	}
}
