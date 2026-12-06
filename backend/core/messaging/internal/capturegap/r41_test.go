// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package capturegap

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// r41L25 is the r41 natural capture move at 25k/s with the broker nodes at
// 84-91 % CPU. The leader change itself lost nothing the sampler could see: the
// incident settled at an estimate of 0, with an upper bound of 4,930 (two
// read brackets of about 100 ms each at 25k/s). The oracle then found 156,961
// acknowledged events missing, about 6.3 s of traffic, and the broker's own
// stream state shows the capture sequence that far behind the MQTT store
// sequence after the step. So the capture stream stopped storing after the
// recovery reads that settled the incident, while it kept its new leader.
func r41L25(later time.Duration) world {
	return world{
		epoch: time.Unix(1000, 0), rate: 25000, stepAt: 74*time.Second + 770*time.Millisecond,
		advise: 5 * time.Millisecond, oldLag: 60 * time.Millisecond,
		newLag: constantLag(60 * time.Millisecond), read: 98 * time.Millisecond,
		oldName: "dc-nats-2", newName: "dc-nats-0",
		later: later, laterFor: 6278440 * time.Microsecond,
	}
}

var r41Laters = []time.Duration{3 * time.Second, 5 * time.Second, 10 * time.Second, 20 * time.Second, 28 * time.Second}

// The recorded outcome, before the fix: estimate 0, lower 0, upper about 4,930,
// low precision, covered, counted 0, nothing unestimated.
func TestMqttCaptureGapR41LossAfterRecoveryIsNotSilent(t *testing.T) {
	for _, later := range r41Laters {
		for _, phase := range r40Phases {
			t.Run(fmt.Sprintf("later %v phase %v", later, phase), func(t *testing.T) {
				w := r41L25(later)
				var tracker Tracker
				w.run(&tracker, 50*time.Second+phase, 200*time.Second)
				require.EqualValues(t, 156961, w.truth())
				require.NoError(t, judge(w.truth(), &tracker))
				require.Equal(t, DeficitGrew, tracker.Last.Reason)
				require.Equal(t, DeficitGrew, tracker.LastUnestimated.Reason)
				require.EqualValues(t, 1, tracker.UnestimatedCount)
				require.True(t, tracker.LastUnestimated.ObservedKnown)
				// The deficit when the rise was confirmed: the loss so far, which
				// may not be all of it.
				require.Greater(t, tracker.LastUnestimated.Observed, 25000.0)
				require.LessOrEqual(t, tracker.LastUnestimated.Observed, float64(w.truth())+5000)
				require.GreaterOrEqual(t, tracker.LastCovered.Upper, tracker.LastUnestimated.Observed,
					"the upper bound is never below a deficit a read has seen")
				require.Zero(t, tracker.Total)
			})
		}
	}
}

// The negative controls: a deficit that rises after the incident settles and
// then drains is capture in flight, not loss. It must not end the incident
// loudly, wherever it falls in the refinement window, and the window still ends.
func TestMqttCaptureGapR41DrainingRiseStaysQuiet(t *testing.T) {
	for _, at := range []time.Duration{3 * time.Second, 15 * time.Second, 28 * time.Second, 30 * time.Second} {
		for _, phase := range r40Phases {
			t.Run(fmt.Sprintf("at %v phase %v", at, phase), func(t *testing.T) {
				w := r41L25(0)
				w.laterFor = 0
				// Capture falls 2 s behind over 4 s, about 50,000 in flight, stays
				// there for 2 s, and catches up with nothing lost.
				w.newLag = func(since time.Duration) time.Duration {
					if since >= at && since < at+6*time.Second {
						return w.oldLag + min(since-at, 4*time.Second)/2
					}
					return w.oldLag
				}
				var tracker Tracker
				w.run(&tracker, 50*time.Second+phase, 200*time.Second)
				require.Zero(t, w.truth())
				require.NoError(t, judge(0, &tracker))
				require.Zero(t, tracker.UnestimatedCount)
				require.Empty(t, tracker.Last.Reason)
			})
		}
	}
}

// The limit this check does not lift: capture that stops storing after the
// refinement window has ended, with no leader change, is attributed to no
// incident. The leader change is still counted at its own, correct, zero.
func TestMqttCaptureGapR41LossAfterTheWindowIsNotAttributed(t *testing.T) {
	w := r41L25(45 * time.Second)
	var tracker Tracker
	w.run(&tracker, 50*time.Second, 200*time.Second)
	require.Empty(t, tracker.Last.Reason)
	require.Zero(t, tracker.UnestimatedCount)
	require.Zero(t, tracker.LastCovered.Estimate)
}
