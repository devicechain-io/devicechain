// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package capturegap

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestMqttCaptureGapOneUsableRecoveryBracketIsEnough(t *testing.T) {
	var tracker Tracker
	tracker.Observe(checkpoint(0, "old", 900, 903, 530))
	tracker.Observe(checkpoint(1, "old", 1000, 1003, 600))

	// Relative to the checkpoint, the upper bounds are -28, -27 and -28.
	// Only the middle read reaches the tolerance, and only at its upper bound.
	require.False(t, tracker.Observe(checkpoint(4, "new", 1100, 1104, 732)))
	require.EqualValues(t, 27, tracker.Incident.Tolerance)
	require.False(t, tracker.Observe(checkpoint(5, "new", 1200, 1204, 831)))
	require.True(t, tracker.Observe(checkpoint(6, "new", 1300, 1304, 932)))
	require.NotNil(t, tracker.Refining)
	require.Zero(t, tracker.UnestimatedCount)
}

func TestMqttCaptureGapRefinementAllowsReadAtNegativeTolerance(t *testing.T) {
	var tracker Tracker
	tracker.Observe(checkpoint(0, "old", 900, 903, 530))
	tracker.Observe(checkpoint(1, "old", 1000, 1003, 600))
	require.True(t, settleAt(&tracker, checkpoint(4, "new", 1100, 1104, 640)))
	require.EqualValues(t, 27, tracker.Refining.Tolerance)

	// The bracket's lower bound is -34, and its upper bound is exactly -27.
	tracker.Observe(checkpoint(7, "new", 4100, 4104, 3731))
	require.NotNil(t, tracker.Refining)
	require.Zero(t, tracker.UnestimatedCount)
}

func TestMqttCaptureGapIdleProofTakesPrecedenceOverUnusableRecovery(t *testing.T) {
	for _, tc := range []struct {
		name    string
		lastAge time.Duration
		covered bool
		reason  string
	}{
		{name: "idle", lastAge: time.Minute, covered: true},
		{name: "recent write", lastAge: time.Second, reason: "recovery_unusable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var tracker Tracker
			pre := checkpoint(1, "old", 1000, 1000, 600)
			pre.MQTTLastAt = pre.At.Add(-tc.lastAge)
			tracker.Observe(pre)
			// Capture catches up by 300 sequences while the MQTT store stays put.
			for second := int64(4); second <= 6; second++ {
				post := checkpoint(second, "new", 1000, 1000, 900)
				post.MQTTLastAt = pre.MQTTLastAt
				require.Equal(t, second == 6 && tc.covered, tracker.Observe(post))
			}
			require.Nil(t, tracker.Refining)
			require.Equal(t, tc.reason, tracker.Last.Reason)
			require.Zero(t, tracker.Total)
			if tc.covered {
				require.Equal(t, tracker.Last, tracker.LastCovered)
				require.Zero(t, tracker.LastUnestimated)
				require.Zero(t, tracker.UnestimatedCount)
			} else {
				require.Zero(t, tracker.LastCovered)
				require.EqualValues(t, 1, tracker.UnestimatedCount)
			}
		})
	}
}

func TestMqttCaptureGapRecoveryUnusableUsesTheExistingCheckpointReason(t *testing.T) {
	at := time.Unix(1000, 0).UTC()
	encode := func(reason string) string {
		last := Result{At: at, Reason: reason}
		data, err := json.Marshal(Tracker{Last: last, LastUnestimated: last, UnestimatedCount: 1})
		require.NoError(t, err)
		return string(data)
	}
	previous := encode(RecoveryTimeout)
	current := encode(RecoveryUnusable)
	const oldReason = `"Reason":"recovery_timeout"`
	const newReason = `"Reason":"recovery_unusable"`
	require.Equal(t, 2, strings.Count(previous, oldReason), "both saved results have the existing Reason field")
	require.JSONEq(t, strings.ReplaceAll(previous, oldReason, newReason), current)
}
