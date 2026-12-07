// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging/internal/capturegap"
	"github.com/stretchr/testify/require"
)

// The capture-gap checkpoint record has exactly one released shape to stay
// compatible with, and it is not v1.12's: v1.12.0 keeps its capture-gap tracker
// in memory only (unexported fields, no bucket, no key), so a v1.12 sampler that
// takes the lease mid-roll never reads what a v1.13 sampler wrote. The other
// reader and writer of this record is the first persisted shape (#3560), whose
// types are frozen below exactly as they were. A record written by either shape
// must decode in the other with encoding/json's defaults, which ignore unknown
// fields and leave absent ones zero.

type captureGapSnapshotV1 struct {
	Started, At                       time.Time
	CaptureGeneration, MQTTGeneration time.Time
	CaptureLeader, MQTTLeader         string
	CaptureSeq, MQTTBefore, MQTTAfter uint64
}

type captureGapResultV1 struct {
	At                            time.Time
	Lower, Estimate, Upper, Width float64
	Reason                        string
}

type captureGapIncidentV1 struct {
	At             time.Time
	Pre            captureGapSnapshotV1
	ExpectedLeader string
	RecoveryAfter  time.Time
	Recovery       []captureGapSnapshotV1
	LastEvidenceAt time.Time
	Resuming       bool
	Paused         time.Duration
	RecoveryPaused time.Duration
}

type captureGapTrackerV1 struct {
	History                         []captureGapSnapshotV1
	LastRead                        captureGapSnapshotV1
	Incident                        *captureGapIncidentV1
	RejectedAt                      time.Time
	AdvisoryGap                     bool
	AdvisoryIDs                     []string
	CoveredThrough                  time.Time
	Last, LastCovered, LastPositive captureGapResultV1
	Total                           float64
}

type captureGapRecordV1 struct {
	LeaseGeneration    time.Time
	Fence              uint64
	Tracker            captureGapTrackerV1
	LastPublishedTotal float64
}

// v1.13.0-rc.4's Refinement, used in both places it can appear in the KV
// record. The surrounding structs embed the shared fields and override the
// fields along each path so decoding always uses the frozen refinement type.
type captureGapRefinementV113 struct {
	Pre       capturegap.Snapshot
	Tolerance float64
	Leader    string
	Settled   time.Time `json:",omitzero"`
	Until     time.Time
	Result    capturegap.Result
	MinLow    float64
	MaxHigh   float64
	MinMid    float64
	Seen      float64   `json:",omitempty"`
	Above     time.Time `json:",omitzero"`
	Grew      bool      `json:",omitempty"`
}

type captureGapIncidentV113 struct {
	capturegap.Incident
	Absorbed *captureGapRefinementV113 `json:",omitempty"`
}

type captureGapTrackerV113 struct {
	capturegap.Tracker
	Incident *captureGapIncidentV113
	Refining *captureGapRefinementV113 `json:",omitempty"`
}

type captureGapRecordV113 struct {
	captureGapRecord
	Tracker captureGapTrackerV113
}

func TestMqttCaptureGapGrowthWindowReadableByV113(t *testing.T) {
	var store captureGapTestKV
	at := time.Unix(1796532455, 0).UTC()
	state, err := claimCaptureGapState(&store, "capture", at, 1)
	require.NoError(t, err)

	read := func(second int, deficit uint64) capturegap.Snapshot {
		when := at.Add(time.Duration(second) * time.Second)
		seq := uint64(second+1) * 1000
		return capturegap.Snapshot{Started: when, At: when, CaptureLeader: "n1", CaptureSeq: seq,
			MQTTBefore: seq + deficit, MQTTAfter: seq + deficit}
	}
	tracker := &state.record.Tracker
	tracker.Refining = &capturegap.Refinement{
		Pre: read(0, 0), Tolerance: 10, Leader: "n1", Settled: at, Until: at.Add(30 * time.Second),
		Result: capturegap.Result{At: at}, MaxHigh: 100, MinLow: 100, MinMid: 100,
	}
	require.NoError(t, state.save())
	require.NotContains(t, string(store.value), `"RiseReads"`)

	tracker.Observe(read(1, 500))
	tracker.Observe(read(2, 100))
	tracker.Observe(read(3, 500))
	require.NoError(t, state.save())
	require.Contains(t, string(store.value), `"RiseReads"`)
	strict := json.NewDecoder(bytes.NewReader(store.value))
	strict.DisallowUnknownFields()
	require.ErrorContains(t, strict.Decode(&captureGapRecordV113{}), `unknown field "RiseReads"`)

	var old captureGapRecordV113
	require.NoError(t, json.Unmarshal(store.value, &old))
	require.EqualValues(t, 1, old.Fence)
	require.NotNil(t, old.Tracker.Refining)
	require.Equal(t, tracker.Refining.Result, old.Tracker.Refining.Result)
	require.Equal(t, tracker.Refining.Pre, old.Tracker.Refining.Pre)
	require.Equal(t, tracker.Refining.Above, old.Tracker.Refining.Above)
	require.Equal(t, tracker.Refining.Seen, old.Tracker.Refining.Seen)

	var restored captureGapRecord
	require.NoError(t, json.Unmarshal(store.value, &restored))
	require.Len(t, restored.Tracker.Refining.RiseReads, 3)
	require.Equal(t, tracker.Refining.RiseReads, restored.Tracker.Refining.RiseReads)

	// A second election nests the same refinement inside the open incident.
	election := at.Add(4 * time.Second)
	require.True(t, tracker.Election("next", "n2", election, election))
	require.NoError(t, state.save())
	require.Contains(t, string(store.value), `"RiseReads"`)
	var absorbed captureGapRecordV113
	require.NoError(t, json.Unmarshal(store.value, &absorbed))
	require.Nil(t, absorbed.Tracker.Refining)
	require.NotNil(t, absorbed.Tracker.Incident)
	require.Equal(t, old.Tracker.Refining, absorbed.Tracker.Incident.Absorbed)
}

// A v1.13 sampler that held the lease mid-rise writes a refinement with Above
// set and no RiseReads. A v1.14 sampler that decodes it starts its growth window
// at its own first read: the half-observed rise neither fires at once nor is
// lost, and a deficit that drains instead ends the incident covered. (A lease
// claim also opens a handover incident that absorbs the refinement; this pins
// the decoded refinement itself, which resume hands back to refine.)
func TestMqttCaptureGapV113RiseTakenOverByGrowthWindow(t *testing.T) {
	at := time.Unix(1796532455, 0).UTC()
	read := func(second int, deficit uint64) capturegap.Snapshot {
		when := at.Add(time.Duration(second) * time.Second)
		seq := uint64(second+1) * 1000
		return capturegap.Snapshot{Started: when, At: when, CaptureLeader: "n1", CaptureSeq: seq,
			MQTTBefore: seq + deficit, MQTTAfter: seq + deficit}
	}
	// What a v1.13 sampler leaves after reads above the bound, the refinement
	// deadline already passed.
	v113 := func() []byte {
		var store captureGapTestKV
		state, err := claimCaptureGapState(&store, "capture", at, 1)
		require.NoError(t, err)
		state.record.Tracker.Refining = &capturegap.Refinement{
			Pre: read(0, 0), Tolerance: 10, Leader: "n1", Settled: at, Until: at.Add(2 * time.Second),
			Result: capturegap.Result{At: at}, MaxHigh: 100, MinLow: 100, MinMid: 100,
		}
		require.NoError(t, state.save())
		var old captureGapRecordV113
		require.NoError(t, json.Unmarshal(store.value, &old))
		old.Tracker.Refining.Above = at.Add(time.Second)
		old.Tracker.Refining.Seen = 510
		payload, err := json.Marshal(old)
		require.NoError(t, err)
		require.NotContains(t, string(payload), `"RiseReads"`)
		return payload
	}

	t.Run("sustained rise", func(t *testing.T) {
		var record captureGapRecord
		require.NoError(t, json.Unmarshal(v113(), &record))
		tracker := &record.Tracker
		require.NotNil(t, tracker.Refining)
		require.Equal(t, at.Add(time.Second), tracker.Refining.Above)
		require.Empty(t, tracker.Refining.RiseReads)
		for second := 4; second < 14; second++ {
			tracker.Observe(read(second, 500))
			require.Zero(t, tracker.UnestimatedCount, "read at %ds is inside the v1.14 sampler's first window", second)
			require.NotNil(t, tracker.Refining, "a pending rise holds the refinement open past its deadline")
		}
		tracker.Observe(read(14, 500))
		require.Nil(t, tracker.Refining)
		require.EqualValues(t, 1, tracker.UnestimatedCount)
		require.Equal(t, capturegap.DeficitGrew, tracker.LastUnestimated.Reason)
	})

	t.Run("drained", func(t *testing.T) {
		var record captureGapRecord
		require.NoError(t, json.Unmarshal(v113(), &record))
		tracker := &record.Tracker
		tracker.Observe(read(4, 100))
		require.Nil(t, tracker.Refining)
		require.Zero(t, tracker.UnestimatedCount)
		require.Empty(t, tracker.Last.Reason)
	})
}

// A record carrying every field this shape added decodes in the first shape,
// with every field the two share intact.
func TestMqttCaptureGapCheckpointReadableByFirstShape(t *testing.T) {
	var store captureGapTestKV
	generation := time.Unix(1796532400, 0).UTC()
	state, err := claimCaptureGapState(&store, "capture", generation, 1)
	require.NoError(t, err)

	at := time.Unix(1796532455, 500_000_000).UTC()
	pre := capturegap.Snapshot{At: at.Add(-time.Second), CaptureLeader: "n1", CaptureSeq: 10, MQTTBefore: 20, MQTTAfter: 21,
		MQTTLastAt: at.Add(-2 * time.Second)}
	estimate := capturegap.Result{At: at, Lower: 374, Estimate: 486, Upper: 598, Width: 224}
	tracker := &state.record.Tracker
	tracker.History = []capturegap.Snapshot{pre}
	tracker.Refining = &capturegap.Refinement{
		Pre: pre, Tolerance: 7, Leader: "n2", Settled: at, Until: at.Add(30 * time.Second),
		Result: estimate, MinLow: 380, MaxHigh: 590, MinMid: 485,
	}
	tracker.Incident = &capturegap.Incident{At: at, Pre: pre, ExpectedLeader: "n2", Tolerance: 7,
		Interrupted: true, Merged: time.Second, Absorbed: tracker.Refining}
	tracker.LastUnestimated = capturegap.Result{
		At: at, Reason: capturegap.RecoveryTimeout, Observed: 118746, ObservedKnown: true,
	}
	tracker.LastCovered, tracker.Total, tracker.UnestimatedCount = estimate, 374, 2
	state.record.LastPublishedTotal, state.record.LastPublishedUnestimated = 374, 2
	require.NoError(t, state.save())

	for _, field := range []string{`"Refining"`, `"LastUnestimated"`, `"Tolerance"`, `"Observed"`, `"ObservedKnown"`,
		`"MQTTLastAt"`, `"Interrupted"`, `"Merged"`, `"Absorbed"`, `"Settled"`, `"UnestimatedCount"`, `"LastPublishedUnestimated"`} {
		require.Contains(t, string(store.value), field, "the fixture must exercise every added field")
	}

	// Negative control: a strict codec would refuse this record, so the plain
	// decode below is what tolerates the added fields.
	strict := json.NewDecoder(bytes.NewReader(store.value))
	strict.DisallowUnknownFields()
	require.Error(t, strict.Decode(&captureGapRecordV1{}))

	var old captureGapRecordV1
	require.NoError(t, json.Unmarshal(store.value, &old))
	require.True(t, old.LeaseGeneration.Equal(generation))
	require.EqualValues(t, 1, old.Fence)
	require.EqualValues(t, 374, old.LastPublishedTotal)
	require.EqualValues(t, 374, old.Tracker.Total)
	require.EqualValues(t, 486, old.Tracker.LastCovered.Estimate)
	require.NotNil(t, old.Tracker.Incident)
	require.Equal(t, "n2", old.Tracker.Incident.ExpectedLeader)
	require.EqualValues(t, 21, old.Tracker.Incident.Pre.MQTTAfter)
	require.Len(t, old.Tracker.History, 1)
}

// A record from the first shape carries none of the added fields. It is claimed
// as is: nothing is refining, no unestimated incident is invented, and an open
// incident resumes with zero tolerance.
func TestMqttCaptureGapCheckpointFromFirstShapeResumes(t *testing.T) {
	at := time.Unix(1796532455, 0).UTC()
	pre := captureGapSnapshotV1{At: at.Add(-time.Second), CaptureLeader: "n1", CaptureSeq: 10, MQTTBefore: 20, MQTTAfter: 21}
	payload, err := json.Marshal(captureGapRecordV1{
		LeaseGeneration: at.Add(-time.Minute),
		Fence:           3,
		Tracker: captureGapTrackerV1{
			History:      []captureGapSnapshotV1{pre},
			LastRead:     pre,
			Incident:     &captureGapIncidentV1{At: at, Pre: pre, ExpectedLeader: "n2", LastEvidenceAt: at},
			LastCovered:  captureGapResultV1{At: at.Add(-time.Hour), Lower: 5, Estimate: 6, Upper: 7, Width: 2},
			LastPositive: captureGapResultV1{At: at.Add(-time.Hour), Lower: 5, Estimate: 6, Upper: 7, Width: 2},
			Total:        5,
		},
		LastPublishedTotal: 5,
	})
	require.NoError(t, err)
	for _, field := range []string{`"Refining"`, `"LastUnestimated"`, `"Tolerance"`, `"Observed"`} {
		require.NotContains(t, string(payload), field)
	}

	// The current shape knows every field the first one wrote.
	strict := json.NewDecoder(bytes.NewReader(payload))
	strict.DisallowUnknownFields()
	require.NoError(t, strict.Decode(&captureGapRecord{}))

	store := captureGapTestKV{revision: 1, value: payload}
	state, err := claimCaptureGapState(&store, "capture", at.Add(-time.Minute), 4)
	require.NoError(t, err)
	tracker := &state.record.Tracker
	require.Nil(t, tracker.Refining)
	require.Zero(t, tracker.LastUnestimated)
	require.NotNil(t, tracker.Incident)
	require.Zero(t, tracker.Incident.Tolerance)
	require.True(t, tracker.Incident.Resuming, "a successor resumes the open incident")
	require.EqualValues(t, 5, tracker.Total)
	require.EqualValues(t, 5, state.record.LastPublishedTotal)

	// The resumed incident still ends loudly when it times out.
	tracker.Invalidate(at.Add(time.Minute), capturegap.RecoveryTimeout)
	require.True(t, tracker.LastUnestimated.At.Equal(at))
	require.Equal(t, capturegap.RecoveryTimeout, tracker.LastUnestimated.Reason)
	require.EqualValues(t, 5, tracker.Total, "an unestimated incident adds nothing to the total")
}

// A sampler term changes hands while a settled incident is narrowing, and the
// successor's first read comes 25 s after its predecessor's last: within the
// production lease, and too long for any checkpoint to bracket. The persisted
// narrowing incident survives the claim, keeps narrowing, and is counted; the
// gap itself is loud.
func TestMqttCaptureGapSuccessorFinishesPersistedRefinement(t *testing.T) {
	var store captureGapTestKV
	generation := time.Unix(1796532400, 0).UTC()
	state, err := claimCaptureGapState(&store, "capture", generation, 1)
	require.NoError(t, err)
	base := time.Unix(1796532500, 0).UTC()
	read := func(second int, leader string, mqtt, capture uint64) capturegap.Snapshot {
		at := base.Add(time.Duration(second) * time.Second)
		return capturegap.Snapshot{Started: at.Add(-time.Millisecond), At: at,
			CaptureGeneration: generation, MQTTGeneration: generation,
			CaptureLeader: leader, MQTTLeader: "mqtt", CaptureSeq: capture, MQTTBefore: mqtt, MQTTAfter: mqtt}
	}
	tracker := &state.record.Tracker
	tracker.Observe(read(1, "old", 1000, 600))
	require.True(t, tracker.Election("election", "new", base.Add(3*time.Second), base.Add(3*time.Second)))
	// The new leader drains 100 it had in flight over the first reads.
	for i, drained := range []uint64{0, 0, 0, 50} {
		n := uint64(i) * 1000
		tracker.Observe(read(4+i, "new", 3100+n, 2064+n+drained))
	}
	require.NotNil(t, tracker.Refining)
	require.EqualValues(t, 586, tracker.LastCovered.Lower, "100 in flight at the election, 50 landed")
	require.NoError(t, state.save())

	successor, err := claimCaptureGapState(&store, "capture", generation, 2)
	require.NoError(t, err)
	tracker = &successor.record.Tracker
	require.NotNil(t, tracker.Refining, "the narrowing incident is in the checkpoint")
	require.False(t, tracker.Observe(read(32, "new", 31100, 30164)))
	require.Equal(t, capturegap.AdvisoryInterrupted, tracker.Last.Reason)
	require.EqualValues(t, 1, tracker.UnestimatedCount)
	require.NotNil(t, tracker.Refining, "still narrowing after the gap")
	require.EqualValues(t, 536, tracker.LastCovered.Lower, "narrowed by what landed in the gap")
	require.Zero(t, tracker.Total)
	for second := 33; tracker.Refining != nil; second++ {
		n := uint64(second-32) * 1000
		tracker.Observe(read(second, "new", 31100+n, 30164+n))
		require.Less(t, second, 60)
	}
	require.EqualValues(t, 536, tracker.Total)
	require.Equal(t, tracker.LastCovered, tracker.LastPositive)
	require.Equal(t, capturegap.AdvisoryInterrupted, tracker.Last.Reason, "the gap stays the newest outcome")
}

func TestMqttCaptureGapSuccessorCountsPersistedAbsorbedLossOnce(t *testing.T) {
	var store captureGapTestKV
	generation := time.Unix(1796532400, 0).UTC()
	state, err := claimCaptureGapState(&store, "capture", generation, 1)
	require.NoError(t, err)
	base := generation.Add(time.Minute)
	read := func(second int, leader string, mqtt, capture uint64) capturegap.Snapshot {
		at := base.Add(time.Duration(second) * time.Second)
		return capturegap.Snapshot{Started: at.Add(-time.Millisecond), At: at,
			CaptureGeneration: generation, MQTTGeneration: generation,
			CaptureLeader: leader, MQTTLeader: "mqtt", CaptureSeq: capture, MQTTBefore: mqtt, MQTTAfter: mqtt}
	}
	tracker := &state.record.Tracker
	tracker.Observe(read(1, "old", 1000, 600))
	election := base.Add(3 * time.Second)
	require.True(t, tracker.Election("first", "new", election, election))
	for second := 4; second <= 7; second++ {
		n := uint64(second-4) * 1000
		tracker.Observe(read(second, "new", 3100+n, 2164+n))
	}
	require.NotNil(t, tracker.Refining)
	const olderLoss = 536
	require.EqualValues(t, olderLoss, tracker.Refining.Result.Lower)
	secondElection := base.Add(8 * time.Second)
	require.True(t, tracker.Election("second", "newer", secondElection, secondElection))
	require.NotNil(t, tracker.Incident)
	require.NotNil(t, tracker.Incident.Absorbed)
	require.Nil(t, tracker.Refining)
	require.Zero(t, tracker.Total)
	require.NoError(t, state.save())

	successor, err := claimCaptureGapState(&store, "capture", generation, 2)
	require.NoError(t, err)
	tracker = &successor.record.Tracker
	require.Zero(t, tracker.Total)
	tracker.Invalidate(secondElection.Add(time.Second), capturegap.GenerationChanged)
	require.EqualValues(t, olderLoss, tracker.Total, "the successor counted the persisted older loss")
	require.EqualValues(t, 1, tracker.UnestimatedCount)
	require.Equal(t, capturegap.Result{At: secondElection, Reason: capturegap.GenerationChanged}, tracker.LastUnestimated)
	require.Nil(t, tracker.Incident)
	require.Nil(t, tracker.Refining)
	require.NoError(t, successor.save())

	next, err := claimCaptureGapState(&store, "capture", generation, 3)
	require.NoError(t, err)
	next.record.Tracker.Invalidate(secondElection.Add(2*time.Second), capturegap.GenerationChanged)
	require.EqualValues(t, olderLoss, next.record.Tracker.Total, "another term cannot count the older loss again")
	require.EqualValues(t, 1, next.record.Tracker.UnestimatedCount)
}
