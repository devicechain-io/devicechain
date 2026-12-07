// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package capturegap

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// settledAt is a settled incident whose recovery brackets allowed a deficit of
// maxHigh, with the given wander tolerance, ready to take refinement reads.
func settledAt(maxHigh, tolerance float64) *Tracker {
	pre := checkpoint(0, "new", 1000, 1000, 1000)
	return &Tracker{Refining: &Refinement{
		Pre: pre, Tolerance: tolerance, Leader: "new",
		Settled: pre.At, Until: pre.At.Add(time.Hour),
		Result: Result{At: pre.At}, MaxHigh: maxHigh,
	}}
}

// deficitRead is an exact read (zero-width bracket) showing the capture
// deficit at the given value, offset after the checkpoint.
func deficitRead(offset time.Duration, deficit uint64) Snapshot {
	s := checkpoint(0, "new", 1000+deficit, 1000+deficit, 1000)
	s.Started, s.At = s.Started.Add(offset), s.At.Add(offset)
	return s
}

// The window is pinned: a rise held for just under GrewFor stays quiet, and one
// held for GrewFor ends the incident loudly. The rise is read at the start and
// again at the end of the window, as the sampler's own reads would.
func TestMqttCaptureGapGrewForIsTenSeconds(t *testing.T) {
	require.Equal(t, 10*time.Second, GrewFor)
	for _, tc := range []struct {
		held time.Duration
		grew bool
	}{
		{9900 * time.Millisecond, false},
		{10 * time.Second, true},
		{10100 * time.Millisecond, true},
	} {
		t.Run(fmt.Sprint(tc.held), func(t *testing.T) {
			tracker := settledAt(100, 10)
			tracker.refine(deficitRead(time.Second, 5000))
			require.False(t, tracker.Refining.Above.IsZero())
			tracker.refine(deficitRead(time.Second+tc.held, 5000))
			if tc.grew {
				require.Nil(t, tracker.Refining, "the incident ended")
				require.Equal(t, DeficitGrew, tracker.LastUnestimated.Reason)
				require.EqualValues(t, 1, tracker.UnestimatedCount)
			} else {
				require.NotNil(t, tracker.Refining, "still narrowing")
				require.False(t, tracker.Refining.Grew)
				require.Zero(t, tracker.UnestimatedCount)
			}
		})
	}
}

// The threshold is pinned: a deficit up to MaxHigh + 2*Tolerance is the
// incident's own bounds plus the wander its upper bound and its lower-bound
// allowance each already include, so it stays quiet; one sequence more starts
// the clock.
func TestMqttCaptureGapGrewThresholdMargin(t *testing.T) {
	for _, tc := range []struct{ maxHigh, tolerance float64 }{{100, 50}, {0, 30}, {400, 7}} {
		edge := uint64(tc.maxHigh + 2*tc.tolerance)
		t.Run(fmt.Sprintf("maxHigh %v tolerance %v", tc.maxHigh, tc.tolerance), func(t *testing.T) {
			at := settledAt(tc.maxHigh, tc.tolerance)
			at.refine(deficitRead(time.Second, edge))
			require.True(t, at.Refining.Above.IsZero(), "at the margin the deficit is within the bounds")

			over := settledAt(tc.maxHigh, tc.tolerance)
			over.refine(deficitRead(time.Second, edge+1))
			require.False(t, over.Refining.Above.IsZero(), "one sequence past the margin starts the clock")
		})
	}
}

// Keep both stream sequences monotonic even when capture catches up.
func growingDeficitRead(offset time.Duration, deficit uint64) Snapshot {
	s := deficitRead(offset, deficit)
	advance := uint64(offset/time.Millisecond) * 100
	s.CaptureSeq += advance
	s.MQTTBefore += advance
	s.MQTTAfter += advance
	return s
}

func TestMqttCaptureGapSustainedRiseWithJitter(t *testing.T) {
	for _, step := range []time.Duration{time.Second, 500 * time.Millisecond} {
		t.Run(step.String(), func(t *testing.T) {
			tracker := settledAt(100, 10)
			// The refinement deadline falls on the first noisy in-bounds read.
			tracker.Refining.Until = tracker.Refining.Settled.Add(3*time.Second + step)
			for offset := time.Duration(0); offset <= 10*time.Second; offset += step {
				deficit := uint64(5000)
				if offset > 0 && offset%(3*time.Second) == 0 {
					deficit = 100
				}
				tracker.Observe(growingDeficitRead(offset+step, deficit))
				if offset < 10*time.Second {
					require.Zero(t, tracker.UnestimatedCount, "read at %v is before the full growth window", offset)
				}
			}
			require.Nil(t, tracker.Refining)
			require.Equal(t, DeficitGrew, tracker.LastUnestimated.Reason)
			require.EqualValues(t, 1, tracker.UnestimatedCount)
			require.Zero(t, tracker.Total)
		})
	}
}

func TestMqttCaptureGapRiseDrainsBeforeGrowthWindow(t *testing.T) {
	const truth = 100
	tracker := settledAt(truth, 10)
	tracker.Refining.MinLow, tracker.Refining.MinMid = truth, truth
	tracker.Refining.Until = tracker.Refining.Settled.Add(5 * time.Second)
	for i := 1; i <= 42; i++ {
		at := time.Duration(i) * 500 * time.Millisecond
		deficit := uint64(5000)
		if at >= GrewFor {
			deficit = truth
		}
		tracker.Observe(growingDeficitRead(at, deficit))
		require.Zero(t, tracker.UnestimatedCount, "the lag drained before the first full window")
	}
	require.Nil(t, tracker.Refining)
	require.Empty(t, tracker.Last.Reason)
	require.LessOrEqual(t, tracker.LastCovered.Lower, float64(truth))
	require.GreaterOrEqual(t, tracker.LastCovered.Upper, float64(truth))
	require.Equal(t, tracker.LastCovered.Lower, tracker.Total)
}

func TestMqttCaptureGapRiseNeedsClearMajority(t *testing.T) {
	for _, above := range []int{7, 8} {
		t.Run(fmt.Sprintf("%d of 12", above), func(t *testing.T) {
			tracker := settledAt(100, 10)
			for i := 0; i < 12; i++ {
				deficit := uint64(5000)
				if i%3 == 1 || (above == 7 && i == 9) {
					deficit = 100
				}
				tracker.Observe(growingDeficitRead(time.Duration(i+1)*920*time.Millisecond, deficit))
			}
			if above == 8 {
				require.Equal(t, DeficitGrew, tracker.LastUnestimated.Reason)
			} else {
				require.Zero(t, tracker.UnestimatedCount)
				require.NotNil(t, tracker.Refining)
			}
		})
	}
}

func TestMqttCaptureGapRiseVotesExpire(t *testing.T) {
	tracker := settledAt(100, 10)
	for second := 1; second <= 32; second++ {
		deficit := uint64(5000)
		if second >= 10 && second <= 21 {
			deficit = 100
		}
		tracker.Observe(growingDeficitRead(time.Duration(second)*time.Second, deficit))
		if second < 32 {
			require.Zero(t, tracker.UnestimatedCount, "earlier votes cannot confirm a new rise")
		}
	}
	require.Equal(t, DeficitGrew, tracker.LastUnestimated.Reason)
}

func TestMqttCaptureGapDiscardsRiseVotesWhenTheRecoveryBoundMoves(t *testing.T) {
	tracker := settledAt(100, 10)
	tracker.refine(growingDeficitRead(time.Second, 500))
	tracker.refine(growingDeficitRead(6*time.Second, 500))
	absorbed := &Incident{Absorbed: tracker.Refining}
	// The intervening incident already accounts for a deficit of 600.
	tracker.resume(absorbed, growingDeficitRead(9*time.Second, 600))
	require.Equal(t, float64(600), tracker.Refining.MaxHigh)

	tracker.refine(growingDeficitRead(11*time.Second, 700))
	require.Zero(t, tracker.UnestimatedCount, "votes against the old bound counted toward a new rise")
	require.NotNil(t, tracker.Refining)
	tracker.refine(growingDeficitRead(21*time.Second, 700))
	require.Nil(t, tracker.Refining)
	require.Equal(t, DeficitGrew, tracker.LastUnestimated.Reason)
}
