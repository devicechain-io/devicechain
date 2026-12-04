// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package capturegap

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const (
	sampleInterval = 30 * time.Second
	maxInterval    = 62 * time.Second
)

func captureGapTestSnapshots() (Snapshot, Snapshot) {
	epoch := time.Unix(1000, 0)
	before := Snapshot{
		At: epoch.Add(time.Minute), CaptureGeneration: epoch, MQTTGeneration: epoch,
		CaptureLeader: "nats-2", CaptureSeq: 600, MQTTBefore: 1000, MQTTAfter: 1003,
	}
	after := before
	after.At = before.At.Add(sampleInterval)
	after.CaptureLeader = "nats-0"
	after.CaptureSeq = 660
	after.MQTTBefore, after.MQTTAfter = 1100, 1104
	return before, after
}

func TestMqttCaptureGapAcrossLeaderChange(t *testing.T) {
	before, after := captureGapTestSnapshots()
	var tracker Tracker
	got, valid := tracker.Observe(before, maxInterval)
	require.False(t, valid, "the first snapshot can only seed a baseline")
	require.Zero(t, got)

	got, valid = tracker.Observe(after, maxInterval)
	require.True(t, valid)
	// Of 100 admitted publishes, 60 acquired capture sequences. The brackets
	// leave up to 3+4 publishes at the boundaries out of the estimate.
	require.EqualValues(t, 37, got)
	require.LessOrEqual(t, uint64(40)-got, uint64(7))
}

func TestMqttCaptureGapNegativeControls(t *testing.T) {
	for _, tt := range []struct {
		name   string
		change func(*Snapshot)
	}{
		{"leader change without a gap", func(s *Snapshot) { s.CaptureSeq = 700 }},
		{"capture advances more than MQTT", func(s *Snapshot) { s.CaptureSeq = 730 }},
		{"sequence gap without a leader change", func(s *Snapshot) { s.CaptureLeader = "nats-2" }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			before, after := captureGapTestSnapshots()
			tt.change(&after)
			var tracker Tracker
			tracker.Observe(before, maxInterval)
			got, valid := tracker.Observe(after, maxInterval)
			require.True(t, valid)
			require.Zero(t, got)
		})
	}
}

func TestMqttCaptureGapInvalidatesUncomparableIntervals(t *testing.T) {
	for _, tt := range []struct {
		name   string
		change func(*Snapshot)
	}{
		{"MQTT counter reset", func(s *Snapshot) { s.MQTTBefore, s.MQTTAfter = 10, 11 }},
		{"capture counter reset", func(s *Snapshot) { s.CaptureSeq = 10 }},
		{"capture recreated above old sequence", func(s *Snapshot) { s.CaptureGeneration = s.At }},
		{"MQTT store recreated above old sequence", func(s *Snapshot) { s.MQTTGeneration = s.At }},
		{"stale previous snapshot", func(s *Snapshot) { s.At = s.At.Add(time.Minute) }},
		{"replayed snapshot", func(s *Snapshot) { s.At = s.At.Add(-sampleInterval) }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			before, after := captureGapTestSnapshots()
			tt.change(&after)
			var tracker Tracker
			tracker.Observe(before, maxInterval)
			got, valid := tracker.Observe(after, maxInterval)
			require.False(t, valid)
			require.Zero(t, got)
		})
	}
}

func TestMqttCaptureGapAfterLeaderlessRead(t *testing.T) {
	before, after := captureGapTestSnapshots()
	leaderless := before
	leaderless.At = before.At.Add(15 * time.Second)
	leaderless.CaptureLeader = ""
	leaderless.MQTTBefore, leaderless.MQTTAfter = 1040, 1042
	after.CaptureLeader = before.CaptureLeader
	var tracker Tracker
	tracker.Observe(before, maxInterval)
	got, valid := tracker.Observe(leaderless, maxInterval)
	require.False(t, valid)
	require.Zero(t, got)
	got, valid = tracker.Observe(after, maxInterval)
	require.True(t, valid)
	require.EqualValues(t, 37, got)
}

func TestMqttCaptureGapRejectsRollbackDuringElection(t *testing.T) {
	before, after := captureGapTestSnapshots()
	leaderless := before
	leaderless.At = before.At.Add(15 * time.Second)
	leaderless.CaptureLeader = ""
	leaderless.MQTTBefore, leaderless.MQTTAfter = 1200, 1201
	var tracker Tracker
	tracker.Observe(before, maxInterval)
	tracker.Observe(leaderless, maxInterval)
	got, valid := tracker.Observe(after, maxInterval)
	require.False(t, valid, "the MQTT source rolled back from its last observed sequence")
	require.Zero(t, got)
}
