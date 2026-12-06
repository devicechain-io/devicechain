// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package capturegap

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// settleR40 drives the r40 step-down until its incident has settled and is
// narrowing, and returns when the next read would start.
func settleR40(t *testing.T, w world, tracker *Tracker) time.Duration {
	at := 280*time.Second + 330*time.Millisecond
	for ; tracker.Refining == nil; at += time.Second {
		if at >= w.elected()+w.advise && tracker.Incident == nil && tracker.LastCovered.At.IsZero() {
			tracker.Election("election", w.newName, w.epoch.Add(w.elected()), w.epoch.Add(w.elected()+w.advise))
		}
		tracker.Observe(w.snapshot(at))
		require.Less(t, at, 320*time.Second, "never settled")
	}
	require.Zero(t, tracker.Total)
	return at
}

// The sampler term changes hands while a settled incident is still narrowing,
// and the successor's first read comes after a gap no checkpoint can bracket:
// the production lease lets a successor wait out most of 30 s. Advisories may
// have been missed in that gap, so it is loud; but the narrowing incident was
// bracketed before the gap opened, and every later deficit from its checkpoint
// still includes its loss, so it finishes narrowing and is counted.
func TestMqttCaptureGapHandoverGapWhileRefiningFinishesTheRefinement(t *testing.T) {
	for _, gap := range []time.Duration{21 * time.Second, 25 * time.Second, 29 * time.Second} {
		t.Run(fmt.Sprintf("gap %v", gap), func(t *testing.T) {
			w := r40Sd2(4 * time.Second)
			var tracker Tracker
			at := settleR40(t, w, &tracker)
			settled := tracker.Refining.Result.At
			tracker.Handover()
			w.run(&tracker, at+gap, 400*time.Second)

			require.Nil(t, tracker.Incident)
			require.Nil(t, tracker.Refining, "the narrowing incident finished")
			require.EqualValues(t, 1, tracker.UnestimatedCount, "the unbracketed gap is loud")
			require.Equal(t, AdvisoryInterrupted, tracker.LastUnestimated.Reason)
			require.Equal(t, AdvisoryInterrupted, tracker.Last.Reason, "the newest outcome is the gap")
			require.True(t, tracker.LastUnestimated.At.After(settled))

			require.Equal(t, settled, tracker.LastCovered.At, "the narrowed incident is the latest covered one")
			require.Positive(t, tracker.Total, "the narrowing estimate was counted")
			require.Equal(t, tracker.LastCovered.Lower, tracker.Total)
			require.Equal(t, tracker.LastCovered, tracker.LastPositive)
			require.LessOrEqual(t, tracker.Total, float64(w.truth()), "never above the loss")
			require.GreaterOrEqual(t, tracker.LastCovered.Upper, float64(w.truth()))
		})
	}
}

// Negative control: the same gap with a second loss inside it. The gap is not
// silent, and its loss is not passed off as the first incident's. The loss
// hides whatever the new leader drained during the gap, so the first incident
// narrows no further than its reads before the gap allow; what is counted stays
// below the loss of the two together.
func TestMqttCaptureGapHandoverGapWithLossIsLoud(t *testing.T) {
	w := r40Sd2(4 * time.Second)
	var tracker Tracker
	at := settleR40(t, w, &tracker)
	provisional := tracker.LastCovered.Lower
	for end := at + 5*time.Second; at < end; at += time.Second {
		tracker.Observe(w.snapshot(at))
	}
	provisional = min(provisional, tracker.LastCovered.Lower)
	tracker.Handover()
	post := at + 25*time.Second
	const missed = 5000 // stored by the broker in the gap, never captured
	for ; post < 400*time.Second && (tracker.Refining != nil || tracker.Incident != nil || tracker.UnestimatedCount == 0); post += time.Second {
		read := w.snapshot(post)
		read.CaptureSeq -= missed
		tracker.Observe(read)
	}
	require.EqualValues(t, 1, tracker.UnestimatedCount)
	require.Equal(t, AdvisoryInterrupted, tracker.LastUnestimated.Reason)
	require.True(t, tracker.LastUnestimated.ObservedKnown)
	require.InDelta(t, float64(missed), tracker.LastUnestimated.Observed, float64(w.truth())/2,
		"the gap's own deficit, not the narrowing incident's as well")
	require.Nil(t, tracker.Refining)
	require.Positive(t, tracker.Total)
	require.LessOrEqual(t, tracker.Total, provisional, "the gap's loss is not counted as the first incident's")
	require.LessOrEqual(t, tracker.Total, float64(w.truth()+missed))
}

// A handover gap the narrowing incident's checkpoint still brackets is measured
// with it, as a second election is: estimated, not loud.
func TestMqttCaptureGapShortHandoverGapWhileRefiningMerges(t *testing.T) {
	w := r40Sd2(4 * time.Second)
	var tracker Tracker
	at := settleR40(t, w, &tracker)
	tracker.Handover()
	w.run(&tracker, at+5*time.Second, 400*time.Second)
	require.Zero(t, tracker.UnestimatedCount)
	require.NoError(t, judge(w.truth(), &tracker))
}

// The successor's first read after the gap sees a new capture leader. The gap
// is unobserved time and does not stretch the narrowing incident's checkpoint
// past the window: the new incident is loud, and the first one is counted.
func TestMqttCaptureGapHandoverGapThenNewLeaderIsLoud(t *testing.T) {
	w := r40Sd2(4 * time.Second)
	var tracker Tracker
	at := settleR40(t, w, &tracker)
	settled := tracker.Refining.Result.At
	tracker.Handover()
	for post := at + 25*time.Second; post < at+40*time.Second; post += time.Second {
		read := w.snapshot(post)
		read.CaptureLeader = "nats-3"
		tracker.Observe(read)
	}
	require.Nil(t, tracker.Incident)
	require.Nil(t, tracker.Refining)
	require.EqualValues(t, 1, tracker.UnestimatedCount)
	require.Equal(t, NoCheckpoint, tracker.LastUnestimated.Reason)
	require.Equal(t, settled, tracker.LastCovered.At)
	require.Positive(t, tracker.Total)
	require.Equal(t, tracker.LastCovered.Lower, tracker.Total)
}

// An incident that absorbed a narrowing one and is then invalidated counts the
// absorbed one as it stands, as an invalidation does with any narrowing incident.
func TestMqttCaptureGapInvalidationCountsTheAbsorbedIncident(t *testing.T) {
	var tracker Tracker
	tracker.Observe(checkpoint(1, "old", 1000, 1000, 600))
	require.True(t, settleAt(&tracker, checkpoint(4, "new", 3100, 3100, 2164)))
	require.True(t, tracker.Election("second", "newer", time.Unix(1008, 0), time.Unix(1008, 0)))
	require.NotNil(t, tracker.Incident.Absorbed)
	tracker.Invalidate(time.Unix(1009, 0), GenerationChanged)
	require.EqualValues(t, 536, tracker.Total)
	require.EqualValues(t, 1, tracker.UnestimatedCount)
	require.Equal(t, GenerationChanged, tracker.Last.Reason)
}

// The broker went quiet after the narrowing incident settled, and stored
// nothing across the handover gap: the gap settles at zero and is the latest
// covered outcome, while the earlier incident is still counted.
func TestMqttCaptureGapIdleHandoverGapWhileRefining(t *testing.T) {
	var tracker Tracker
	tracker.Observe(checkpoint(1, "old", 1000, 1000, 600))
	require.True(t, settleAt(&tracker, checkpoint(4, "new", 3100, 3100, 2164)))
	quiet := func(second int64) Snapshot {
		s := checkpoint(second, "new", 5100, 5100, 4164)
		s.MQTTLastAt = time.Unix(1006, 0)
		return s
	}
	for second := int64(7); second <= 30; second++ {
		require.True(t, tracker.Observe(quiet(second)))
	}
	require.NotNil(t, tracker.Refining)
	tracker.Handover()
	require.True(t, tracker.Observe(quiet(55)))
	require.Zero(t, tracker.UnestimatedCount)
	require.Nil(t, tracker.Refining)
	require.Equal(t, Result{At: time.Unix(1030, 0)}, tracker.LastCovered, "the idle gap is the latest covered outcome")
	require.EqualValues(t, 536, tracker.Total)
	require.EqualValues(t, 536, tracker.LastPositive.Lower)
}
