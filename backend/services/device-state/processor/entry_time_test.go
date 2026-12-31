// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"github.com/devicechain-io/dc-device-state/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

// The live projections stamp each reading at the SAMPLE's instant, not the message's.
//
// 🔴 This is the surface a person actually looks at — the "latest" card on a dashboard —
// and it is the one that used to disagree with its own history chart about the same
// reading. The projection honoured the sample's time (leniently, silently ignoring an
// unparseable one) while the history table flattened every reading in a batch onto the
// message's. Both now read the same already-decided value off the resolved entry, so the
// two cannot drift apart again: there is no rule left here to reimplement differently.
//
// The fixtures give the samples instants DISTINCT from the envelope's on purpose. With
// everything set to one time, a projection that read the envelope would pass every
// assertion below while being exactly wrong.

// measurementMessage marshals a resolved measurement batch onto the wire as
// device-management publishes it, one sample per entry with its own instant.
func measurementMessage(t *testing.T, deviceToken string, envelope time.Time,
	samples []struct {
		at    time.Time
		name  string
		value string
	}) messaging.Message {
	t.Helper()
	entries := make([]resolvedevent.ResolvedMeasurementsEntry, 0, len(samples))
	for _, s := range samples {
		entries = append(entries, resolvedevent.ResolvedMeasurementsEntry{
			OccurredTime: s.at,
			Entries:      []resolvedevent.ResolvedMeasurementEntry{{Name: s.name, Value: s.value}},
		})
	}
	event := &resolvedevent.ResolvedEvent{
		Source:            mqttTestSource,
		SourceDeviceToken: deviceToken,
		EventType:         eventtype.Measurement,
		OccurredTime:      envelope,
		ProcessedTime:     envelope,
		Payload:           &resolvedevent.ResolvedMeasurementsPayload{Entries: entries},
	}
	encoded, err := resolvedevent.MarshalResolvedEvent(event)
	if err != nil {
		t.Fatalf("marshal resolved event: %v", err)
	}
	return messaging.Message{Subject: locationTestSubject, Value: encoded}
}

func loadProjectedMeasurement(t *testing.T, sp *StateProcessor, ctx context.Context,
	token, name string) model.LatestMeasurement {
	t.Helper()
	api := sp.Api.(*model.Api)
	var m model.LatestMeasurement
	if err := api.RDB.DB(ctx).Where("device_token = ? AND name = ?", token, name).First(&m).Error; err != nil {
		t.Fatalf("load latest measurement %s/%s: %v", token, name, err)
	}
	return m
}

func averageMessage(t *testing.T, envelope, sample time.Time, value string) messaging.Message {
	t.Helper()
	encoded, err := resolvedevent.MarshalResolvedEvent(&resolvedevent.ResolvedEvent{
		Source:            mqttTestSource,
		SourceDeviceToken: "probe",
		DeviceIncarnation: 7,
		EventType:         eventtype.Measurement,
		OccurredTime:      envelope,
		ProcessedTime:     envelope,
		AverageOf:         &resolvedevent.PAverageOf{EventId: []byte("0123456789abcdef0123456789abcdef"), StreamSeq: 9},
		Payload: &resolvedevent.ResolvedMeasurementsPayload{Entries: []resolvedevent.ResolvedMeasurementsEntry{{
			OccurredTime: sample,
			Entries:      []resolvedevent.ResolvedMeasurementEntry{{Name: "avg", Value: value, Derived: true}},
		}}},
	})
	require.NoError(t, err)
	return messaging.Message{Subject: messaging.ScopedSubject("instance1", "tenant1", streams.CalculatedAverages), Value: encoded}
}

func TestIndependentAverageReaderProjectsAndAcknowledges(t *testing.T) {
	sp := newLocationProcessor(t)
	at := time.Unix(1700000000, 0).UTC()
	ctx := core.WithTenant(context.Background(), "tenant1")
	acked := make(chan struct{})
	msg := averageMessage(t, at, at, "17").WithAckCallback(func() { close(acked) })
	WithAverages(oneAverage{t, msg})(sp)
	WithoutInactivityMonitor()(sp)
	sp.ResolvedEventsReader = eofStateReader{}
	require.NoError(t, sp.Initialize(ctx))
	require.NoError(t, sp.Start(ctx))
	defer sp.Stop(ctx)
	select {
	case <-acked:
		require.Equal(t, 17.0, loadProjectedMeasurement(t, sp, ctx, "probe", "avg").Value.Float64)
		require.False(t, loadState(t, sp, ctx, "probe").LastActivityTime.Valid)
	case <-time.After(5 * time.Second):
		t.Fatal("average reader did not acknowledge")
	}
}

// oneAverage hands over a single message, as the manager's optional consumer does.
type oneAverage struct {
	t   *testing.T
	msg messaging.Message
}

func (o oneAverage) RunOptionalConsumer(_ context.Context, suffix string, handle func([]messaging.Message) []messaging.Message) {
	require.Equal(o.t, streams.CalculatedAverages, suffix)
	require.Empty(o.t, handle([]messaging.Message{o.msg}))
}

func TestLateAverageCannotReplaceLatest(t *testing.T) {
	sp := newLocationProcessor(t)
	ctx := core.WithTenant(context.Background(), "tenant1")
	at := time.Unix(1700000000, 0).UTC()
	// The older sample arrives in a later envelope. A retry also keeps the first value.
	sp.mergeOne(ctx, averageMessage(t, at, at, "22.5"))
	sp.mergeOne(ctx, averageMessage(t, at.Add(time.Minute), at.Add(-time.Minute), "10"))
	sp.mergeOne(ctx, averageMessage(t, at.Add(time.Hour), at, "12"))
	got := loadProjectedMeasurement(t, sp, ctx, "probe", "avg")
	require.Equal(t, 22.5, got.Value.Float64)
	require.Equal(t, at, got.OccurredTime)
}

func TestAverageLeavesLastSeenAlone(t *testing.T) {
	sp := newLocationProcessor(t)
	ctx := core.WithTenant(context.Background(), "tenant1")
	at := time.Unix(1700000000, 0).UTC()
	sp.mergeOne(ctx, ofIncarnation(t, locationMessage(t, "probe", at, nil), 7))
	before := loadState(t, sp, ctx, "probe")
	require.True(t, before.LastActivityTime.Valid)
	later := at.Add(time.Minute)
	sp.mergeOne(ctx, averageMessage(t, later, later, "20"))
	require.Equal(t, 20.0, loadProjectedMeasurement(t, sp, ctx, "probe", "avg").Value.Float64)
	require.Equal(t, before, loadState(t, sp, ctx, "probe"))
}

// ofIncarnation is msg from the device with that database id; 0 is an event of a release without them.
func ofIncarnation(t *testing.T, msg messaging.Message, id uint64) messaging.Message {
	t.Helper()
	ev, err := resolvedevent.UnmarshalResolvedEvent(msg.Value)
	require.NoError(t, err)
	ev.DeviceIncarnation = id
	msg.Value, err = resolvedevent.MarshalResolvedEvent(ev)
	require.NoError(t, err)
	return msg
}

// A token can be used again by another customer's device. An average may reach the projection before
// that device's first report, so it waits, on any delivery, until the row is known to be its own.
func TestAverageWaitsForItsDevicesRow(t *testing.T) {
	at := time.Unix(1700000000, 0).UTC()
	ctx := core.WithTenant(context.Background(), "tenant1")
	for name, earlier := range map[string]uint64{"row without an incarnation": 0, "row of the previous device": 5} {
		t.Run(name, func(t *testing.T) {
			sp := newLocationProcessor(t)
			sp.mergeOne(ctx, ofIncarnation(t, locationMessage(t, "probe", at, nil), earlier))
			ack := &factAck{}
			first := averageMessage(t, at.Add(time.Minute), at.Add(time.Minute), "20")
			other := averageMessage(t, at, at, "3") // of a device with no row: not kept waiting by the first
			ev, err := resolvedevent.UnmarshalResolvedEvent(other.Value)
			require.NoError(t, err)
			ev.SourceDeviceToken = "other"
			other.Value, err = resolvedevent.MarshalResolvedEvent(ev)
			require.NoError(t, err)
			held := sp.mergeAverages(ctx, []messaging.Message{
				messaging.NewConsumedMessage(first.Subject, first.Value, messaging.MaxDeliver, nil, ack), other})
			require.Len(t, held, 1)
			require.Zero(t, ack.acked)
			require.Equal(t, 3.0, loadProjectedMeasurement(t, sp, ctx, "other", "avg").Value.Float64)
			require.Empty(t, latestNames(t, sp, "probe"))

			if earlier == 0 { // as the orphan sweep does
				require.NoError(t, sp.Api.(*model.Api).RDB.DB(ctx).Model(&model.DeviceState{}).
					Where("device_token = ?", "probe").UpdateColumn("incarnation", 7).Error)
			} else {
				sp.mergeOne(ctx, ofIncarnation(t, locationMessage(t, "probe", at.Add(time.Minute), nil), 7))
			}
			require.Empty(t, sp.mergeAverages(ctx, held))
			require.Equal(t, 1, ack.acked)
			require.Equal(t, 20.0, loadProjectedMeasurement(t, sp, ctx, "probe", "avg").Value.Float64)
		})
	}
}

func latestNames(t *testing.T, sp *StateProcessor, device string) (names []string) {
	t.Helper()
	require.NoError(t, sp.Api.(*model.Api).RDB.DB(core.WithTenant(context.Background(), "tenant1")).
		Model(&model.LatestMeasurement{}).Where("device_token = ?", device).Pluck("name", &names).Error)
	return names
}

// A lock that never comes free must not keep the process from stopping, nor use up the message.
func TestAverageMergeEndsWithTheProcess(t *testing.T) {
	sp := newLocationProcessor(t)
	at := time.Unix(1700000000, 0).UTC()
	ctx, cancel := context.WithCancel(context.Background())
	blocked := &blockedMerges{DeviceStateApi: sp.Api, started: cancel}
	sp.Api = blocked
	msg, ack := averageMessage(t, at, at, "20"), &factAck{}
	require.Empty(t, sp.mergeAverages(ctx, []messaging.Message{
		messaging.NewConsumedMessage(msg.Subject, msg.Value, messaging.MaxDeliver, nil, ack)}))
	require.Zero(t, ack.acked)
	require.Equal(t, 1, blocked.calls, "a cancelled merge is not tried again")
}

// blockedMerges waits as PostgreSQL waits for a lock: until the statement's context ends.
type blockedMerges struct {
	model.DeviceStateApi
	started func()
	calls   int
}

func (b *blockedMerges) MergeProjectionBatch(ctx context.Context, _ []model.ProjectionUpdate) error {
	b.calls++
	b.started()
	if ctx.Done() == nil {
		return nil // nothing could ever end it: the test sees the acknowledgement
	}
	<-ctx.Done()
	return ctx.Err()
}

// Each key in a batch is projected at its own sample's instant.
func TestLatestMeasurementKeepsTheSamplesInstant(t *testing.T) {
	sp := newLocationProcessor(t)
	ctx := core.WithTenant(context.Background(), "tenant1")
	envelope := time.Date(2026, 8, 9, 12, 0, 0, 0, time.UTC)
	buffered := envelope.Add(-90 * time.Second)

	sp.mergeOne(context.Background(), measurementMessage(t, "probe-01", envelope, []struct {
		at    time.Time
		name  string
		value string
	}{
		{buffered, "temperature", "21.5"},
		{envelope, "humidity", "48"},
	}))

	temp := loadProjectedMeasurement(t, sp, ctx, "probe-01", "temperature")
	if !temp.OccurredTime.Equal(buffered) {
		t.Fatalf("the buffered reading is projected at %v, want its own instant %v",
			temp.OccurredTime, buffered)
	}
	humidity := loadProjectedMeasurement(t, sp, ctx, "probe-01", "humidity")
	if !humidity.OccurredTime.Equal(envelope) {
		t.Fatalf("the live reading is projected at %v, want %v", humidity.OccurredTime, envelope)
	}
}

// The sample's instant is also the ORDERING key the newer-wins guard compares on, so the
// NEWEST reading in a batch wins wherever it sits in the batch.
//
// 🔴 THE ORDER OF THE TWO SAMPLES BELOW IS THE TEST. On the message's time they are
// simultaneous, and the guard is strictly-newer, so an equal time never overwrites: the
// FIRST entry wins and every later one in the same upload is silently discarded. Putting
// the older reading first is therefore what makes this discriminating — with the newer one
// first, a message-time projection reaches the right answer by accident and the test proves
// nothing. For a store-and-forward device uploading oldest-first, which is the normal
// shape, that accident is the everyday case: the stalest reading in the buffer became the
// device's "latest" value.
func TestTheNewestSampleInABatchWins(t *testing.T) {
	sp := newLocationProcessor(t)
	ctx := core.WithTenant(context.Background(), "tenant1")
	envelope := time.Date(2026, 8, 9, 12, 0, 0, 0, time.UTC)

	sp.mergeOne(context.Background(), measurementMessage(t, "probe-02", envelope, []struct {
		at    time.Time
		name  string
		value string
	}{
		{envelope.Add(-5 * time.Minute), "temperature", "18.0"},
		{envelope, "temperature", "22.5"},
	}))

	got := loadProjectedMeasurement(t, sp, ctx, "probe-02", "temperature")
	if !got.OccurredTime.Equal(envelope) {
		t.Fatalf("the projection is stamped %v, want the newest sample's instant %v",
			got.OccurredTime, envelope)
	}
	if !got.Value.Valid || got.Value.Float64 != 22.5 {
		t.Fatalf("the newest reading must survive a batch that uploads oldest-first; got %+v", got.Value)
	}
}

// The last-known-position projection reads the fix's own instant for the same reason.
func TestLatestLocationKeepsTheFixesInstant(t *testing.T) {
	sp := newLocationProcessor(t)
	ctx := core.WithTenant(context.Background(), "tenant1")
	envelope := time.Date(2026, 8, 9, 12, 0, 0, 0, time.UTC)
	fixTaken := envelope.Add(-2 * time.Minute)

	sp.mergeOne(context.Background(), locationMessage(t, "rover-02", envelope,
		[]resolvedevent.ResolvedLocationEntry{{
			Latitude: str("33.749"), Longitude: str("-84.388"), OccurredTime: fixTaken,
		}}))

	got := loadProjectedLocation(t, sp, ctx, "rover-02")
	if !got.OccurredTime.Equal(fixTaken) {
		t.Fatalf("the fix is projected at %v, want the instant it was taken %v",
			got.OccurredTime, fixTaken)
	}
	// Connectivity is a property of the MESSAGE, not of the fix: a device that uploads a
	// two-minute-old position was heard from just now, so its liveness advances to the
	// envelope. Reading the fix's time here would age a live device by the depth of its
	// upload buffer, which for a store-and-forward tracker is hours.
	state := loadState(t, sp, ctx, "rover-02")
	if !state.LastActivityTime.Valid || !state.LastActivityTime.Time.Equal(envelope) {
		t.Fatalf("last activity is %v, want the message's time %v", state.LastActivityTime, envelope)
	}
}
