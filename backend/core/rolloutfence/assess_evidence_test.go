// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rolloutfence

import (
	"strings"
	"testing"
	"time"
)

// AssessEvidence is the raise's own rule over evidence read elsewhere: every case below is a
// reason assess returns, reached through the exported wrapper, plus the two ways the wrapper
// itself could lose the evidence (a record for another process, and a drained record).
func TestAssessEvidence(t *testing.T) {
	const now = int64(1_000_000)
	lifetime := time.Minute
	digest := "sha256:" + strings.Repeat("a", 64)
	running := Process{Area: "event-management", PodUID: "u1", PodName: "p1", Incarnation: "containerd://1", ImageDigest: digest, State: Running}
	fresh := func() *Evidence {
		return &Evidence{Area: running.Area, PodUID: running.PodUID, PodName: running.PodName, Incarnation: running.Incarnation,
			ImageDigest: digest, Level: 2, LastSeenMillis: now - 1000}
	}
	for _, tc := range []struct {
		name   string
		p      Process
		ev     func() *Evidence
		level  int64
		reason Reason
	}{
		{"fresh evidence at the level", running, fresh, 2, ""},
		{"no record", running, func() *Evidence { return nil }, 2, MissingAdvertisement},
		{"record of another incarnation", running, func() *Evidence { e := fresh(); e.Incarnation = "containerd://0"; return e }, 2, MissingAdvertisement},
		{"drained record", running, func() *Evidence { e := fresh(); e.Drained = true; return e }, 2, MissingAdvertisement},
		{"stale heartbeat", running, func() *Evidence { e := fresh(); e.LastSeenMillis = now - 2*lifetime.Milliseconds(); return e }, 2, StaleAdvertisement},
		{"heartbeat from the future", running, func() *Evidence { e := fresh(); e.LastSeenMillis = now + 1; return e }, 2, StaleAdvertisement},
		{"advertised another image", running, func() *Evidence { e := fresh(); e.ImageDigest = "sha256:" + strings.Repeat("b", 64); return e }, 2, ChangedImage},
		{"protocol below the requirement", running, fresh, 3, ProtocolTooLow},
		{"not running", Process{Area: running.Area, PodUID: "u1", Incarnation: "containerd://1", State: Pending}, fresh, 2, ProcessNotRunning},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := AssessEvidence(tc.p, tc.ev(), now, lifetime, tc.level); got != tc.reason {
				t.Fatalf("AssessEvidence = %q, want %q", got, tc.reason)
			}
		})
	}
}
