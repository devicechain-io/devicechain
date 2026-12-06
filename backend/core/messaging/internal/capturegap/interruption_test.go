// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package capturegap

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// A disconnect hides the advisory for an election that hands capture back to
// the same server, and no read lands in the blank. The interrupted advisory
// window is itself an incident: estimated when a checkpoint brackets it, and
// loud when none does, never a silent loss.
func TestMqttCaptureGapMissedSameLeaderElectionIsNotSilent(t *testing.T) {
	for _, phase := range r40Phases {
		t.Run(fmt.Sprintf("phase %v", phase), func(t *testing.T) {
			w := r40Sd2(2 * time.Second)
			w.newName, w.missed = w.oldName, true
			var tracker Tracker
			w.run(&tracker, 280*time.Second+phase, 400*time.Second)
			require.NoError(t, judge(w.truth(), &tracker))
			require.NotZero(t, tracker.Total, "the window was bracketed, so its loss is counted")
		})
	}
}

// The sampler term changed hands (or its connection dropped) for longer than
// an incident may stay open, with devices publishing. Nothing can say whether
// an election happened in that window.
func TestMqttCaptureGapLongInterruptionIsLoud(t *testing.T) {
	for _, handover := range []bool{false, true} {
		t.Run(fmt.Sprintf("handover %v", handover), func(t *testing.T) {
			var tracker Tracker
			for second := int64(1); second <= 5; second++ {
				n := uint64(second) * 1000
				tracker.Observe(checkpoint(second, "old", n, n, n-400))
			}
			post := checkpoint(45, "old", 45000, 45000, 40000)
			if handover {
				tracker.Handover()
			} else {
				tracker.Interrupted(post.Started)
			}
			require.False(t, tracker.Observe(post))
			require.Nil(t, tracker.Incident)
			require.Equal(t, AdvisoryInterrupted, tracker.Last.Reason)
			require.Equal(t, AdvisoryInterrupted, tracker.LastUnestimated.Reason)
			require.True(t, tracker.LastUnestimated.At.Equal(time.Unix(1005, 0)), "from the last read that saw advisories")
			require.True(t, tracker.LastUnestimated.ObservedKnown)
			require.EqualValues(t, 1, tracker.UnestimatedCount)
			require.Zero(t, tracker.Total)
		})
	}
}

// idleCheckpoint is a read of a broker whose MQTT store last stored anything a
// minute before second.
func idleCheckpoint(second int64, leader string, lastStored time.Duration) Snapshot {
	s := checkpoint(second, leader, 5000, 5000, 4000)
	s.MQTTLastAt = s.At.Add(-lastStored)
	return s
}

// With nothing stored in the MQTT store across the window, nothing can have
// been lost, whether or not a checkpoint brackets it.
func TestMqttCaptureGapIdleWindowSettlesAtZero(t *testing.T) {
	t.Run("long interruption", func(t *testing.T) {
		var tracker Tracker
		tracker.Observe(idleCheckpoint(1, "old", time.Minute))
		tracker.Handover()
		require.True(t, tracker.Observe(idleCheckpoint(60, "old", 2*time.Minute)))
		require.Empty(t, tracker.Last.Reason)
		require.True(t, tracker.LastUnestimated.At.IsZero())
		require.Zero(t, tracker.UnestimatedCount)
		require.Equal(t, Result{At: time.Unix(1001, 0)}, tracker.LastCovered)
	})
	// The first sampler term of a release: an election comes before any read
	// old enough to serve as its checkpoint.
	t.Run("election without a checkpoint", func(t *testing.T) {
		var tracker Tracker
		tracker.Observe(idleCheckpoint(1, "old", time.Minute))
		require.True(t, tracker.Election("election", "new", time.Unix(1002, 0), time.Unix(1002, 0)))
		require.False(t, tracker.Observe(idleCheckpoint(3, "new", time.Minute)))
		require.False(t, tracker.Observe(idleCheckpoint(4, "new", time.Minute)))
		require.True(t, tracker.Observe(idleCheckpoint(5, "new", time.Minute)))
		require.Empty(t, tracker.Last.Reason)
		require.True(t, tracker.LastUnestimated.At.IsZero())
		require.Zero(t, tracker.Total)
	})
}

// Negative controls for the idle proof: a store that took writes inside the
// window, or a read that cannot say when it last did, proves nothing.
func TestMqttCaptureGapIdleProofNeedsAnIdleStore(t *testing.T) {
	for _, tc := range []struct {
		name       string
		lastStored time.Duration // before each read
		moved      bool
	}{
		{"store written just before the election", 5 * time.Second, false},
		{"store written within the window margin", 21 * time.Second, false},
		{"last stored time unknown", 0, false},
		{"sequence moved during recovery", time.Minute, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var tracker Tracker
			read := func(second int64, leader string) Snapshot {
				s := idleCheckpoint(second, leader, tc.lastStored)
				if tc.lastStored == 0 {
					s.MQTTLastAt = time.Time{}
				}
				if tc.moved && second >= 4 {
					s.MQTTBefore, s.MQTTAfter = 5001, 5001
				}
				return s
			}
			tracker.Observe(read(1, "old"))
			require.True(t, tracker.Election("election", "new", time.Unix(1002, 0), time.Unix(1002, 0)))
			tracker.Observe(read(3, "new"))
			tracker.Observe(read(4, "new"))
			tracker.Observe(read(5, "new"))
			tracker.Observe(read(6, "new"))
			require.Equal(t, NoCheckpoint, tracker.LastUnestimated.Reason)
			require.EqualValues(t, 1, tracker.UnestimatedCount)
		})
	}
}

// Every unestimated ending is counted once, so an alert can see each one no
// matter how long ago its incident began.
func TestMqttCaptureGapCountsEachUnestimatedIncident(t *testing.T) {
	var tracker Tracker
	tracker.Observe(checkpoint(1, "old", 1000, 1000, 600))
	require.True(t, tracker.Election("first", "new", time.Unix(1004, 0), time.Unix(1004, 0)))
	tracker.Invalidate(time.Unix(1005, 0), GenerationChanged)
	require.EqualValues(t, 1, tracker.UnestimatedCount)
	tracker.Invalidate(time.Unix(1006, 0), GenerationChanged)
	require.EqualValues(t, 1, tracker.UnestimatedCount, "no incident, nothing to count")
	tracker.Observe(checkpoint(10, "new", 9000, 9000, 8000))
	require.False(t, settleAt(&tracker, checkpoint(40, "newer", 40000, 40000, 39000)))
	require.Equal(t, NoCheckpoint, tracker.Last.Reason)
	require.EqualValues(t, 2, tracker.UnestimatedCount)
}

// A second election right after the first incident settles, while the new
// leader is still draining what it had in flight. The first incident's
// provisional bound overstates its loss and must not be counted as final: the
// two are measured together from the first checkpoint.
func TestMqttCaptureGapR40SecondElectionWhileNarrowingIsNotOverCounted(t *testing.T) {
	for _, decay := range []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second} {
		t.Run(fmt.Sprintf("decay %v", decay), func(t *testing.T) {
			w := r40Sd2(decay)
			var tracker Tracker
			at := 280*time.Second + 330*time.Millisecond
			for ; tracker.Refining == nil; at += time.Second {
				if at >= w.elected()+w.advise && tracker.Incident == nil && tracker.LastCovered.At.IsZero() {
					tracker.Election("election", w.newName, w.epoch.Add(w.elected()), w.epoch.Add(w.elected()+w.advise))
				}
				tracker.Observe(w.snapshot(at))
				require.Less(t, at, 320*time.Second, "never settled")
			}
			if decay == 8*time.Second {
				require.Greater(t, tracker.LastCovered.Lower, float64(w.truth()), "the r40 over-count, before refinement")
			}
			// The same server is re-elected at once; nothing more is lost.
			second := w.epoch.Add(at)
			require.True(t, tracker.Election("second", w.newName, second, second))
			require.Zero(t, tracker.Total, "the provisional bound is not final")
			w.run(&tracker, at, 400*time.Second)
			require.NoError(t, judge(w.truth(), &tracker))
		})
	}
}
