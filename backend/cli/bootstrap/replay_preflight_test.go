// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"slices"
	"testing"
)

// Both writer areas are required whatever the profile enables, so a profile without one is
// reported as a missing workload rather than silently judged on fewer processes; a live
// publisher is required exactly when it is enabled. The live-inventory checks are in
// replay_preflight_apiserver_test.go (Linux, envtest).
func TestReplayRequiredAreas(t *testing.T) {
	for _, tc := range []struct {
		enabled, want []string
	}{
		{nil, []string{"device-management", "event-management"}},
		{[]string{"user-management", "event-sources"}, []string{"device-management", "event-management", "event-sources"}},
		{[]string{"event-sources", "sparkplug-ingest", "lwm2m-ingest", "device-state"},
			[]string{"device-management", "event-management", "event-sources", "lwm2m-ingest", "sparkplug-ingest"}},
	} {
		if got := replayRequiredAreas(tc.enabled); !slices.Equal(got, tc.want) {
			t.Errorf("replayRequiredAreas(%v) = %v, want %v", tc.enabled, got, tc.want)
		}
	}
}

// The first activation (no watermark) requests Recreate for event-management ALONE: device-management
// and the publishers keep their own strategy, and event-sources must never be recreated.
func TestReplayRolloutPlan(t *testing.T) {
	if got := replayRolloutPlan(false).Recreate; !slices.Equal(got, []string{"event-management"}) {
		t.Fatalf("first activation requests Recreate for %v, want event-management alone", got)
	}
	if got := replayRolloutPlan(true).Recreate; len(got) != 0 {
		t.Fatalf("a sealed watermark requests Recreate for %v, want none", got)
	}
}
