// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rolloutfence

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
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

// DepartureBlockers is the raise's departure rule read-only: over the same ledger rows and the
// same inventory it must name exactly the departure blockers Status names. The cases are the
// ones the rule distinguishes — a departed Pod with a fresh heartbeat, one long expired, an
// older container incarnation that exited, an undrained record nothing accounts for, and a
// departed Pod the inventory cannot confirm (its UID is alive again).
func TestDepartureBlockersMatchStatus(t *testing.T) {
	db, ledger := openLedger(t)
	live := process(eventArea, "live")
	fresh := process(eventArea, "gone-fresh")
	expired := process(eventArea, "gone-expired")
	exited := process(eventArea, "live")
	exited.Incarnation = "container-0"
	unseen := process(eventArea, "unseen")
	reused := process(eventArea, "live")
	reused.Incarnation = "container-9"
	for _, p := range []Process{live, fresh, expired, exited, unseen, reused} {
		register(t, ledger, p, 1)
	}
	expire(t, db, expired)
	fresh.State, expired.State, exited.State, reused.State = Departed, Departed, ContainerExited, Departed
	inventory := []Process{live, fresh, expired, exited, reused}

	status, err := ledger.Status(t.Context(), map[string]int64{eventArea: 1}, observed(inventory...))
	require.NoError(t, err)
	var want []Blocker
	for _, b := range status.Blockers {
		if b.Reason == UnexpiredDeparture || b.Reason == UnconfirmedDeparture {
			want = append(want, b)
		}
	}
	require.Len(t, want, 4, "the fixture must exercise every departure reason: %+v", status.Blockers)

	var rows []advertisementRow
	require.NoError(t, db.Find(&rows).Error)
	evidence := make([]Evidence, 0, len(rows))
	for _, r := range rows {
		evidence = append(evidence, Evidence{Area: r.Area, PodUID: r.PodUID, PodName: r.PodName, Incarnation: r.Incarnation,
			ImageDigest: r.ImageDigest, Level: r.Level, LastSeenMillis: r.LastSeen, Drained: r.ImageDigest == drainedDigest})
	}
	now, err := databaseMillis(db)
	require.NoError(t, err)
	require.Equal(t, want, DepartureBlockers(inventory, evidence, now, time.Minute))
}
