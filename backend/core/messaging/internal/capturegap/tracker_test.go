// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package capturegap

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func checkpoint(second int64, leader string, before, after, capture uint64) Snapshot {
	at := time.Unix(1000+second, 0)
	return Snapshot{
		Started: at.Add(-time.Millisecond), At: at,
		CaptureGeneration: time.Unix(1000, 0), MQTTGeneration: time.Unix(1000, 0),
		CaptureLeader: leader, MQTTLeader: "mqtt",
		CaptureSeq: capture, MQTTBefore: before, MQTTAfter: after,
	}
}

func settleAt(t *Tracker, first Snapshot) bool {
	t.Observe(first)
	for i := 0; i < 2; i++ {
		first.Started = first.Started.Add(time.Second)
		first.At = first.At.Add(time.Second)
		first.CaptureSeq += 1000
		first.MQTTBefore += 1000
		first.MQTTAfter += 1000
		if t.Observe(first) {
			return true
		}
	}
	return false
}

func TestMqttCaptureGapR39Skew(t *testing.T) {
	for _, phase := range []time.Duration{-600 * time.Millisecond, 0, 600 * time.Millisecond} {
		pre := checkpoint(1, "old", 1000, 1100, 600)
		post := checkpoint(5, "new", 3038, 3162, 2164)
		pre.Started, pre.At = pre.Started.Add(phase), pre.At.Add(phase)
		post.Started, post.At = post.Started.Add(phase), post.At.Add(phase)
		var tracker Tracker
		require.False(t, tracker.Observe(pre))
		tracker.Reject(time.Unix(1004, 0))
		require.True(t, settleAt(&tracker, post))
		require.EqualValues(t, 374, tracker.Last.Lower, "the old inner-only estimate")
		require.EqualValues(t, 598, tracker.Last.Upper)
		require.EqualValues(t, 224, tracker.Last.Width)
		require.EqualValues(t, 486, tracker.Last.Estimate)
		require.LessOrEqual(t, tracker.Last.Lower, float64(486))
		require.GreaterOrEqual(t, tracker.Last.Upper, float64(486))
		require.True(t, tracker.Last.LowPrecision())

		require.True(t, tracker.Observe(checkpoint(8, "new", 6038, 6162, 5164)))
		require.Zero(t, tracker.Total, "a settled incident is counted once its refinement ends")
		for second := int64(9); second <= 38; second++ {
			n := uint64(second-8) * 1000
			require.True(t, tracker.Observe(checkpoint(second, "new", 6038+n, 6162+n, 5164+n)))
		}
		require.Nil(t, tracker.Refining)
		require.EqualValues(t, 374, tracker.Total)
		require.True(t, tracker.Observe(checkpoint(40, "new", 38038, 38162, 37164)))
		require.EqualValues(t, 374, tracker.Total, "subsequent polls cannot count the incident again")
	}
}

func TestMqttCaptureGapExactWithZeroWidth(t *testing.T) {
	var tracker Tracker
	tracker.Observe(checkpoint(1, "old", 1050, 1050, 600))
	require.True(t, settleAt(&tracker, checkpoint(4, "new", 3100, 3100, 2164)))
	require.EqualValues(t, 486, tracker.Last.Lower)
	require.EqualValues(t, 486, tracker.Last.Estimate)
	require.EqualValues(t, 486, tracker.Last.Upper)
	require.Zero(t, tracker.Last.Width)
	require.False(t, tracker.Last.LowPrecision())
}

func TestMqttCaptureGapNegativeControls(t *testing.T) {
	t.Run("sequence gap without an election", func(t *testing.T) {
		var tracker Tracker
		tracker.Observe(checkpoint(1, "old", 1000, 1000, 600))
		tracker.Reject(time.Unix(1004, 0))
		require.True(t, settleAt(&tracker, checkpoint(5, "old", 3050, 3050, 2164)))
		require.Zero(t, tracker.Total)
		require.True(t, tracker.Last.At.IsZero())
	})
	t.Run("matched traffic with skew", func(t *testing.T) {
		var tracker Tracker
		tracker.Observe(checkpoint(1, "old", 1000, 1100, 600))
		require.True(t, settleAt(&tracker, checkpoint(4, "new", 2000, 2100, 1600)))
		require.Zero(t, tracker.Last.Lower)
		require.Zero(t, tracker.Last.Estimate, "average the signed endpoints before clipping")
		require.EqualValues(t, 100, tracker.Last.Upper)
		require.True(t, tracker.Last.LowPrecision())
		require.True(t, tracker.LastPositive.At.IsZero())
	})
}

func TestMqttCaptureGapSameLeaderAdvisoryAndDuplicate(t *testing.T) {
	var tracker Tracker
	tracker.Observe(checkpoint(1, "old", 1000, 1000, 600))
	election := time.Unix(1004, 0)
	require.True(t, tracker.Election("advisory", "old", election, election))
	require.False(t, tracker.Election("advisory", "old", election, election.Add(time.Second)))
	require.True(t, settleAt(&tracker, checkpoint(5, "old", 3050, 3050, 2164)))
	tracker.finishRefinement()
	require.EqualValues(t, 486, tracker.Total)
	require.False(t, tracker.Election("delayed", "old", election, election.Add(5*time.Second)))
	require.EqualValues(t, 486, tracker.Total)
}

func TestMqttCaptureGapMergesElectionsAndWaitsForSettlement(t *testing.T) {
	var tracker Tracker
	tracker.Observe(checkpoint(1, "old", 1000, 1000, 600))
	tracker.Observe(checkpoint(4, "", 1100, 1100, 5))
	tracker.Observe(checkpoint(5, "interim", 2000, 2000, 1500))
	// Continued loss after the second election prevents using its first read.
	tracker.Observe(checkpoint(6, "new", 3000, 3000, 2300))
	require.True(t, tracker.Last.At.IsZero())
	require.True(t, settleAt(&tracker, checkpoint(7, "new", 4000, 4000, 3114)))
	tracker.finishRefinement()
	require.EqualValues(t, 486, tracker.Total)
	require.Equal(t, time.Unix(1004, 0), tracker.Last.At)
	require.Equal(t, time.Unix(1009, 0), tracker.CoveredThrough)
}

func TestMqttCaptureGapIncompleteCoverage(t *testing.T) {
	for _, tc := range []struct {
		name   string
		reason string
		change func(*Snapshot)
	}{
		{"MQTT counter reset", SequenceRegressed, func(s *Snapshot) { s.MQTTBefore, s.MQTTAfter = 10, 11 }},
		{"capture counter reset", SequenceRegressed, func(s *Snapshot) { s.CaptureSeq = 10 }},
		{"capture recreated", GenerationChanged, func(s *Snapshot) { s.CaptureGeneration = s.At }},
		{"MQTT store recreated", GenerationChanged, func(s *Snapshot) { s.MQTTGeneration = s.At }},
		{"missing guarded endpoint", NoCheckpoint, func(s *Snapshot) { s.At = s.At.Add(-2 * time.Second) }},
		{"recovery timeout", RecoveryTimeout, func(s *Snapshot) { s.At = s.At.Add(maxWindow) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var tracker Tracker
			tracker.Observe(checkpoint(1, "old", 1000, 1000, 600))
			advisory := time.Unix(1004, 0)
			if tc.reason == RecoveryTimeout {
				require.True(t, tracker.Election("election", "new", advisory, advisory))
			}
			post := checkpoint(4, "new", 3050, 3050, 2164)
			tc.change(&post)
			post.Started = post.At.Add(-time.Millisecond)
			settleAt(&tracker, post)
			require.Equal(t, tc.reason, tracker.Last.Reason)
			require.Zero(t, tracker.Total)
		})
	}
}

func TestMqttCaptureGapDiscardsRecoveryBracketAlreadyInFlightAtAdvisory(t *testing.T) {
	var tracker Tracker
	tracker.Observe(checkpoint(1, "old", 1000, 1000, 600))
	overlapping := checkpoint(4, "old", 2000, 2000, 1600)
	require.True(t, tracker.Election("advisory", "old", overlapping.At, overlapping.At))
	require.False(t, tracker.Observe(overlapping))
	require.Empty(t, tracker.Incident.Recovery)
	require.True(t, settleAt(&tracker, checkpoint(5, "old", 3050, 3050, 2164)))
	tracker.finishRefinement()
	require.EqualValues(t, 486, tracker.Total)
}

func TestMqttCaptureGapRejectsRollbackAfterLeaderlessRead(t *testing.T) {
	var tracker Tracker
	tracker.Observe(checkpoint(1, "old", 1000, 1000, 600))
	tracker.Observe(checkpoint(4, "", 4000, 4001, 0))
	require.False(t, tracker.Observe(checkpoint(5, "new", 3050, 3050, 2164)))
	require.Equal(t, SequenceRegressed, tracker.Last.Reason)
	require.Zero(t, tracker.Total)
}

func TestMqttCaptureGapIncludesAllSettlementBrackets(t *testing.T) {
	var tracker Tracker
	tracker.Observe(checkpoint(1, "old", 1000, 1000, 600))
	require.False(t, tracker.Observe(checkpoint(4, "new", 1100, 1100, 700)))
	require.False(t, tracker.Observe(checkpoint(5, "new", 1200, 1210, 800)))
	require.True(t, tracker.Observe(checkpoint(6, "new", 1310, 1320, 900)))
	require.Zero(t, tracker.Last.Lower)
	require.EqualValues(t, 20, tracker.Last.Upper, "each interval can contain ten further missing captures")
	require.Zero(t, tracker.Last.Estimate, "the smallest settled deficit")
	tracker.finishRefinement()
	require.Zero(t, tracker.Total, "the legacy counter uses the conservative lower bound")
}

func TestMqttCaptureGapIgnoresReplayedSnapshot(t *testing.T) {
	var tracker Tracker
	pre := checkpoint(1, "old", 1000, 1000, 600)
	tracker.Observe(pre)
	replayed := checkpoint(1, "new", 1050, 1050, 600)
	require.False(t, tracker.Observe(replayed))
	require.Equal(t, pre, tracker.LastRead)
	require.Equal(t, []Snapshot{pre}, tracker.History)
	require.Nil(t, tracker.Incident)
	require.Zero(t, tracker.Total)
}

// Capture can apply more than the MQTT store accepted since the checkpoint by
// as much as its lag wandered before it: the bounds clamp at zero.
func TestMqttCaptureGapCaptureAdvancesMoreThanMQTT(t *testing.T) {
	var tracker Tracker
	tracker.Observe(checkpoint(0, "old", 900, 903, 530))
	tracker.Observe(checkpoint(1, "old", 1000, 1003, 600))
	require.True(t, settleAt(&tracker, checkpoint(4, "new", 1100, 1104, 730)))
	require.EqualValues(t, 27, tracker.Last.Upper, "the tolerance")
	require.Zero(t, tracker.Last.Lower)
	require.Zero(t, tracker.Last.Estimate)
	tracker.finishRefinement()
	require.Zero(t, tracker.Total)
	require.Zero(t, tracker.UnestimatedCount)
}

// Beyond that it cannot have: the checkpoint was taken with capture further
// behind than its lag ever wandered, so the reads bracket nothing and the
// incident ends without an estimate rather than at zero.
func TestMqttCaptureGapCaptureAdvancesBeyondTolerance(t *testing.T) {
	var tracker Tracker
	tracker.Observe(checkpoint(0, "old", 900, 903, 530))
	tracker.Observe(checkpoint(1, "old", 1000, 1003, 600))
	require.False(t, settleAt(&tracker, checkpoint(4, "new", 1100, 1104, 732)))
	require.Equal(t, Result{At: time.Unix(1004, 0).Add(-time.Millisecond), Reason: RecoveryUnusable}, tracker.Last)
	require.Equal(t, tracker.Last, tracker.LastUnestimated, "no deficit was observed")
	require.EqualValues(t, 1, tracker.UnestimatedCount)
	require.Zero(t, tracker.Total)
	require.Nil(t, tracker.Incident)
	require.Nil(t, tracker.Refining)
}

// A read during refinement that falls below the checkpoint by more than the
// tolerance shows the same thing about the checkpoint the estimate was
// narrowed from: the incident ends without one instead of at its lower bound.
func TestMqttCaptureGapRefinementFallsBeyondTolerance(t *testing.T) {
	var tracker Tracker
	tracker.Observe(checkpoint(0, "old", 900, 903, 530))
	tracker.Observe(checkpoint(1, "old", 1000, 1003, 600))
	require.True(t, settleAt(&tracker, checkpoint(4, "new", 1100, 1104, 640)))
	require.EqualValues(t, 30, tracker.Last.Lower, "settled on a positive deficit")
	settled := tracker.Last.At
	require.NotNil(t, tracker.Refining)
	// Below the checkpoint, within the tolerance: the lag wandering, as before.
	tracker.Observe(checkpoint(7, "new", 4100, 4104, 3714))
	require.NotNil(t, tracker.Refining)
	require.Zero(t, tracker.UnestimatedCount)
	require.Empty(t, tracker.Last.Reason)
	tracker.Observe(checkpoint(9, "new", 6000, 6004, 6000))
	require.Nil(t, tracker.Refining)
	require.Equal(t, Result{At: settled, Reason: RecoveryUnusable}, tracker.Last)
	require.Equal(t, tracker.Last, tracker.LastUnestimated)
	require.EqualValues(t, 1, tracker.UnestimatedCount)
	require.Zero(t, tracker.Total, "the lower bound it had is not counted")
}

func TestMqttCaptureGapOriginalLeaderReturns(t *testing.T) {
	var tracker Tracker
	tracker.Observe(checkpoint(1, "old", 1000, 1003, 600))
	require.False(t, tracker.Observe(checkpoint(4, "", 1040, 1042, 5)))
	require.True(t, settleAt(&tracker, checkpoint(5, "old", 1100, 1104, 660)))
	require.EqualValues(t, 37, tracker.Last.Lower)
	tracker.finishRefinement()
	require.EqualValues(t, 37, tracker.Total)
}
