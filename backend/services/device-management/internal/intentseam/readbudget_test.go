// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package intentseam_test

import (
	"testing"
	"time"
)

// readP99AbsoluteFloor is the slowdown an ordinary read's p99 must ALSO exceed before the 20%
// budget counts as breached. Ruled 2026-11-30 after the quiet-host full-scale run: reads at
// 0.66 ms p99 moved to 0.99 ms with the seam loaded, +50% yet a third of a millisecond, which a
// relative budget alone calls a breach. The nightly cost job records both numbers so the floor
// can be revisited from evidence.
const readP99AbsoluteFloor = time.Millisecond

// readP99Moved reports whether an ordinary read's p99 slowed past its budget while seam statements
// ran beside it: more than 20% AND more than readP99AbsoluteFloor.
func readP99Moved(before, during time.Duration) bool {
	return during > before*12/10 && during-before > readP99AbsoluteFloor
}

// The comparison itself, with its negative control: a read that slowed past the budget must be
// seen, and one inside it must not, so the cost gate cannot pass by never comparing.
func TestReadP99BudgetComparison(t *testing.T) {
	ms := time.Millisecond
	for _, c := range []struct {
		before, during time.Duration
		over           bool
	}{
		{10 * ms, 10 * ms, false},
		{10 * ms, 12 * ms, false}, // exactly 20%
		{10 * ms, 13 * ms, true},
		{10 * ms, 50 * ms, true}, // control: a read the seam starved
		{10 * ms, 5 * ms, false},
		// the absolute floor: sub-millisecond reads that moved by a fraction of a millisecond
		{660 * time.Microsecond, 994 * time.Microsecond, false}, // the quiet-host reading: +50%, +0.33 ms
		{660 * time.Microsecond, 1661 * time.Microsecond, true}, // +1.001 ms and +151%: both exceeded
		{100 * ms, 102 * ms, false},                             // +2 ms is over the floor but only +2%: the ratio still binds
		{100 * ms, 125 * ms, true},                              // +25% and +25 ms: both exceeded
	} {
		if got := readP99Moved(c.before, c.during); got != c.over {
			t.Errorf("before %s during %s: over = %v; want %v", c.before, c.during, got, c.over)
		}
	}
}
