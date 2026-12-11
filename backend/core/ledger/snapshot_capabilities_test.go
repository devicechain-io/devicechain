// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package ledger

import "testing"

func TestSnapshotPlanCapabilityFailsClosed(t *testing.T) {
	known := SnapshotPlanCapabilities{
		ContractVersion: 1, DriverProtocol: 2, SupportedKinds: []string{"config.set"},
		MaxTargets: 256, MaxKeys: 1, MaxIntentBytes: 16384, StartActivated: true,
	}
	if !known.CanStart("config.set") {
		t.Fatal("known response with explicit activation should be available")
	}
	if (*SnapshotPlanCapabilities)(nil).CanStart("config.set") {
		t.Fatal("old responder without a capability must leave start unavailable")
	}
	for _, tc := range []struct {
		name   string
		change func(*SnapshotPlanCapabilities)
	}{
		{"absent fields", func(c *SnapshotPlanCapabilities) { *c = SnapshotPlanCapabilities{} }},
		{"unknown contract", func(c *SnapshotPlanCapabilities) { c.ContractVersion++ }},
		{"unknown protocol", func(c *SnapshotPlanCapabilities) { c.DriverProtocol++ }},
		{"old protocol", func(c *SnapshotPlanCapabilities) { c.DriverProtocol = 1 }},
		{"absent kind", func(c *SnapshotPlanCapabilities) { c.SupportedKinds = nil }},
		{"dormant", func(c *SnapshotPlanCapabilities) { c.StartActivated = false }},
		{"absent target ceiling", func(c *SnapshotPlanCapabilities) { c.MaxTargets = 0 }},
		{"unknown key ceiling", func(c *SnapshotPlanCapabilities) { c.MaxKeys = 2 }},
		{"absent byte ceiling", func(c *SnapshotPlanCapabilities) { c.MaxIntentBytes = 0 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := known
			tc.change(&c)
			if c.CanStart("config.set") {
				t.Fatal("start unexpectedly available")
			}
		})
	}
	known.SupportedKinds = []string{"unknown"}
	if known.CanStart("unknown") {
		t.Fatal("activation cannot make an unknown kind available")
	}
}
