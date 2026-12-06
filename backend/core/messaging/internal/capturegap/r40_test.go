// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package capturegap

import (
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// judge holds one finished incident to the estimator's contract against the
// loss the world model knows. A covered incident must bracket the truth, land
// within 10 % of it and be counted by its lower bound. An incident that ended
// without an estimate must say so, never read as no loss.
func judge(truth uint64, t *Tracker) error {
	if t.Incident != nil || t.Refining != nil {
		return fmt.Errorf("incident still open")
	}
	want := float64(truth)
	if t.Last.Reason != "" {
		u := t.LastUnestimated
		if u.At.IsZero() || !u.At.Equal(t.Last.At) || u.Reason != t.Last.Reason {
			return fmt.Errorf("incident ended %s with no unestimated record: a silent loss of %d", t.Last.Reason, truth)
		}
		if t.Total != 0 {
			return fmt.Errorf("an unestimated incident was counted: %v", t.Total)
		}
		return nil
	}
	c := t.LastCovered
	switch {
	case c.At.IsZero():
		if truth > 0 {
			return fmt.Errorf("no incident for a loss of %d", truth)
		}
		return nil
	case c.Lower > want:
		return fmt.Errorf("lower bound %v above the truth %d", c.Lower, truth)
	case c.Upper < want:
		return fmt.Errorf("upper bound %v below the truth %d", c.Upper, truth)
	case math.Abs(c.Estimate-want) > 0.1*want:
		return fmt.Errorf("estimate %v not within 10%% of %d", c.Estimate, truth)
	case t.Total != c.Lower:
		return fmt.Errorf("counted %v, want the lower bound %v", t.Total, c.Lower)
	}
	return nil
}

// r40Sd2 is the r40 forced step-down that over-counted: 12k/s, the capture
// leader moved off the node holding the MQTT store leader at T0+300.33 s, and
// 274 acknowledged events were lost. The bounds the old estimator reported,
// 454.5 in [383, 526], are what this model gives when the new leader starts
// with 15 ms more apply lag than the old one and drains it over seconds:
// its in-flight messages count as lost until they land.
func r40Sd2(decay time.Duration) world {
	return world{
		epoch: time.Unix(1000, 0), rate: 12000, stepAt: 300*time.Second + 330*time.Millisecond,
		blank: 23 * time.Millisecond, advise: 5 * time.Millisecond, oldLag: 10 * time.Millisecond,
		newLag: func(since time.Duration) time.Duration {
			extra := float64(15*time.Millisecond) * math.Exp(-since.Seconds()/decay.Seconds())
			return 10*time.Millisecond + time.Duration(extra)
		},
		read: 2 * time.Millisecond, oldName: "nats-2", newName: "nats-1",
	}
}

// r40L20 is the natural capture move under 20k/s overload: about six seconds
// without a capture leader, and a capture apply lag that wanders by tens of
// milliseconds between reads. Before the fix the recovery brackets could not
// agree within their own few-millisecond widths, the incident timed out, and
// nothing was reported.
func r40L20(oldWander, newWander time.Duration) world {
	wander := func(amplitude time.Duration, at time.Duration) time.Duration {
		x := at.Seconds()
		return time.Duration(float64(amplitude) * (math.Sin(x*7.3) + math.Sin(x*13.7+1)) / 2)
	}
	w := world{
		epoch: time.Unix(1000, 0), rate: 20000, stepAt: 990*time.Second + 330*time.Millisecond,
		blank: 6 * time.Second, advise: 5 * time.Millisecond, oldLag: 60 * time.Millisecond,
		newLag: constantLag(60 * time.Millisecond), read: 5 * time.Millisecond,
		oldName: "nats-2", newName: "nats-1",
	}
	w.jitter = func(at time.Duration) time.Duration {
		if at < w.elected() {
			return wander(oldWander, at)
		}
		return wander(newWander, at)
	}
	return w
}

var r40Phases = []time.Duration{0, 100 * time.Millisecond, 250 * time.Millisecond, 330 * time.Millisecond,
	500 * time.Millisecond, 670 * time.Millisecond, 900 * time.Millisecond}

func TestMqttCaptureGapR40StepDownDrainingNewLeader(t *testing.T) {
	for _, decay := range []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second} {
		for _, phase := range r40Phases {
			t.Run(fmt.Sprintf("decay %v phase %v", decay, phase), func(t *testing.T) {
				w := r40Sd2(decay)
				var tracker Tracker
				w.run(&tracker, 280*time.Second+phase, 400*time.Second)
				require.EqualValues(t, 276, w.truth())
				require.NoError(t, judge(w.truth(), &tracker))
				require.LessOrEqual(t, tracker.LastPositive.Lower, float64(w.truth()))
			})
		}
	}
}

// The settled bounds are shown before they are counted: the first result is
// the one r40 reported, and it narrows onto the truth as the lag drains.
func TestMqttCaptureGapR40ProvisionalEstimateNarrows(t *testing.T) {
	w := r40Sd2(8 * time.Second)
	var tracker Tracker
	for at := 280*time.Second + 330*time.Millisecond; tracker.Refining == nil; at += time.Second {
		tracker.Observe(w.snapshot(at))
		require.Less(t, at, 320*time.Second, "never settled")
	}
	provisional := tracker.LastCovered
	require.Greater(t, provisional.Lower, float64(w.truth()), "the r40 over-count, before refinement")
	require.Zero(t, tracker.Total, "not counted while it narrows")
	require.True(t, tracker.LastPositive.At.IsZero())
	w.run(&tracker, w.elected()+5*time.Second, 400*time.Second)
	require.NoError(t, judge(w.truth(), &tracker))
	require.Less(t, tracker.LastCovered.Lower, provisional.Lower)
}

func TestMqttCaptureGapR40NaturalMoveUnderOverloadSettles(t *testing.T) {
	for _, wander := range []time.Duration{0, 10 * time.Millisecond, 20 * time.Millisecond, 40 * time.Millisecond} {
		for _, phase := range r40Phases {
			t.Run(fmt.Sprintf("wander %v phase %v", wander, phase), func(t *testing.T) {
				w := r40L20(wander, wander)
				var tracker Tracker
				w.run(&tracker, 960*time.Second+phase, 1100*time.Second)
				require.EqualValues(t, 120000, w.truth())
				require.Empty(t, tracker.Last.Reason)
				require.NoError(t, judge(w.truth(), &tracker))
			})
		}
	}
}

// When the new leader cannot keep up, its apply lag grows for longer than the
// incident may stay open: the recovery cannot be told apart from continuing
// loss and the incident times out. It must end loudly, with the deficit it saw.
func TestMqttCaptureGapR40UnsettledRecoveryIsLoud(t *testing.T) {
	for _, phase := range r40Phases {
		t.Run(fmt.Sprintf("phase %v", phase), func(t *testing.T) {
			w := r40L20(5*time.Millisecond, 5*time.Millisecond)
			// 20 ms more behind every second, for half a minute, then caught up.
			w.newLag = func(since time.Duration) time.Duration {
				if since > 30*time.Second {
					return w.oldLag
				}
				return w.oldLag + since/50
			}
			var tracker Tracker
			w.run(&tracker, 960*time.Second+phase, 1100*time.Second)
			require.Equal(t, RecoveryTimeout, tracker.Last.Reason)
			require.NoError(t, judge(w.truth(), &tracker))
			u := tracker.LastUnestimated
			require.True(t, u.ObservedKnown)
			// The deficit is the loss plus the backlog at the last read: at most
			// the 20 s window's growth, 400 ms of traffic, and the wander.
			require.GreaterOrEqual(t, u.Observed, float64(w.truth()))
			require.LessOrEqual(t, u.Observed, float64(w.truth())+w.rate*0.41)
			require.Zero(t, tracker.Total)
			require.True(t, tracker.LastPositive.At.IsZero())
		})
	}
}

// The judge is worth nothing until it has been shown to fail: each planted
// defect alone must be refused.
func TestMqttCaptureGapR40JudgeControls(t *testing.T) {
	at := time.Unix(1300, 0)
	covered := func(lower, estimate, upper float64) *Tracker {
		r := Result{At: at, Lower: lower, Estimate: estimate, Upper: upper, Width: upper - lower}
		return &Tracker{Last: r, LastCovered: r, LastPositive: r, Total: lower}
	}
	require.NoError(t, judge(274, covered(250, 276, 300)))
	require.ErrorContains(t, judge(274, covered(383, 454.5, 526)), "lower bound 383 above the truth 274")
	require.ErrorContains(t, judge(274, covered(200, 230, 260)), "upper bound")
	require.ErrorContains(t, judge(274, covered(100, 200, 400)), "not within 10%")
	short := covered(250, 276, 300)
	short.Total = 0
	require.ErrorContains(t, judge(274, short), "counted 0")

	silent := &Tracker{Last: Result{At: at, Reason: RecoveryTimeout}}
	require.ErrorContains(t, judge(118746, silent), "silent loss of 118746")
	loud := &Tracker{Last: silent.Last, LastUnestimated: Result{At: at, Reason: RecoveryTimeout}}
	require.NoError(t, judge(118746, loud))
	loud.Total = 5
	require.ErrorContains(t, judge(118746, loud), "was counted")
	require.ErrorContains(t, judge(118746, &Tracker{}), "no incident")
	require.ErrorContains(t, judge(1, &Tracker{Refining: &Refinement{}}), "still open")
}

func TestMqttCaptureGapUnestimatedReasons(t *testing.T) {
	t.Run("generation change during an incident", func(t *testing.T) {
		var tracker Tracker
		tracker.Observe(checkpoint(1, "old", 1000, 1000, 600))
		require.True(t, tracker.Election("election", "new", time.Unix(1004, 0), time.Unix(1004, 0)))
		tracker.Invalidate(time.Unix(1005, 0), GenerationChanged)
		require.Equal(t, Result{At: time.Unix(1004, 0), Reason: GenerationChanged}, tracker.LastUnestimated,
			"a counter from another generation is not compared")
	})
	t.Run("no checkpoint before the incident", func(t *testing.T) {
		var tracker Tracker
		tracker.Observe(checkpoint(1, "old", 1000, 1000, 600))
		require.False(t, settleAt(&tracker, checkpoint(2, "new", 2000, 2000, 1100)))
		require.Equal(t, NoCheckpoint, tracker.Last.Reason)
		require.Equal(t, NoCheckpoint, tracker.LastUnestimated.Reason)
		require.False(t, tracker.LastUnestimated.ObservedKnown)
	})
	t.Run("a timeout seen only through rejected reads", func(t *testing.T) {
		var tracker Tracker
		tracker.Observe(checkpoint(1, "old", 1000, 1000, 600))
		require.True(t, tracker.Election("election", "new", time.Unix(1004, 0), time.Unix(1004, 0)))
		tracker.Reject(time.Unix(1004, 0).Add(maxWindow + time.Second))
		require.Equal(t, RecoveryTimeout, tracker.LastUnestimated.Reason)
		require.False(t, tracker.LastUnestimated.ObservedKnown, "no read after the election")
	})
	t.Run("a covered incident is not unestimated", func(t *testing.T) {
		var tracker Tracker
		tracker.Observe(checkpoint(1, "old", 1000, 1000, 600))
		require.True(t, settleAt(&tracker, checkpoint(4, "new", 3100, 3100, 2164)))
		tracker.Invalidate(time.Unix(1010, 0), GenerationChanged)
		require.True(t, tracker.LastUnestimated.At.IsZero())
		require.EqualValues(t, 536, tracker.Total, "the refining incident is counted before its checkpoint goes")
	})
}

func TestMqttCaptureGapToleranceIgnoresEarlierIncidents(t *testing.T) {
	var tracker Tracker
	tracker.Observe(checkpoint(1, "old", 1000, 1000, 600))
	// The same leader is re-elected, so only the checkpoint fence separates
	// the loss from the healthy reads after it.
	require.True(t, tracker.Election("election", "old", time.Unix(1004, 0), time.Unix(1004, 0)))
	require.True(t, settleAt(&tracker, checkpoint(5, "old", 3100, 3100, 2164)))
	for second := int64(8); second <= 12; second++ {
		n := uint64(second-7) * 1000
		tracker.Observe(checkpoint(second, "old", 5100+n, 5100+n, 4164+n))
	}
	require.Zero(t, tracker.tolerance(time.Unix(1012, 0)), "the earlier loss is not wander")
	tracker.History[len(tracker.History)-1].CaptureSeq -= 40
	require.EqualValues(t, 40, tracker.tolerance(time.Unix(1012, 0)))
}

// A checkpoint taken at the bottom of the lag's wander makes the loss look
// larger by the depth of that dip. The lower bound gives the wander back.
func TestMqttCaptureGapLowerBoundAllowsForWanderAtTheCheckpoint(t *testing.T) {
	var tracker Tracker
	tracker.Observe(checkpoint(1, "old", 1000, 1000, 600))
	tracker.Observe(checkpoint(2, "old", 2000, 2000, 1600))
	tracker.Observe(checkpoint(3, "old", 3000, 3000, 2640)) // 40 fewer in flight
	require.True(t, tracker.Election("election", "new", time.Unix(1006, 0), time.Unix(1006, 0)))
	// 100 lost; the new leader has the usual 400 in flight.
	require.True(t, settleAt(&tracker, checkpoint(7, "new", 7000, 7000, 6500)))
	tracker.finishRefinement()
	require.EqualValues(t, 100, tracker.LastCovered.Lower)
	require.EqualValues(t, 180, tracker.LastCovered.Upper)
	require.EqualValues(t, 140, tracker.LastCovered.Estimate)
}

// A second election while the first incident is still narrowing does not count
// the first's provisional bound: the second is measured from the first's
// checkpoint and counts both once it settles.
func TestMqttCaptureGapElectionWhileRefiningMergesTheFirst(t *testing.T) {
	var tracker Tracker
	pre := checkpoint(1, "old", 1000, 1000, 600)
	tracker.Observe(pre)
	require.True(t, settleAt(&tracker, checkpoint(4, "new", 3100, 3100, 2164)))
	require.NotNil(t, tracker.Refining)
	require.Zero(t, tracker.Total)
	require.True(t, tracker.Election("second", "newer", time.Unix(1008, 0), time.Unix(1008, 0)))
	require.Nil(t, tracker.Refining)
	require.Zero(t, tracker.Total)
	require.True(t, tracker.LastPositive.At.IsZero())
	require.NotNil(t, tracker.Incident)
	require.Equal(t, pre, tracker.Incident.Pre)
	require.Equal(t, 2*time.Second, tracker.Incident.Merged, "settled at 1006, re-elected at 1008")
	// 100 more lost in the second election.
	require.True(t, settleAt(&tracker, checkpoint(9, "newer", 8100, 8100, 7064)))
	tracker.finishRefinement()
	require.EqualValues(t, 636, tracker.Total)
}
