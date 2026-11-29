// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package intentseam_test

import (
	"testing"
	"time"
)

// readP99Moved reports whether an ordinary read's p99 slowed past its 20% budget while seam
// statements ran beside it.
func readP99Moved(before, during time.Duration) bool { return during > before*12/10 }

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
	} {
		if got := readP99Moved(c.before, c.during); got != c.over {
			t.Errorf("before %s during %s: over = %v; want %v", c.before, c.during, got, c.over)
		}
	}
}
