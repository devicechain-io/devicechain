// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func newReplayCommitFixture(t *testing.T) (*FailedReplay, context.Context, model.ReplayItem, resolvedevent.ResolvedEvent, model.FailedEventRecord) {
	t.Helper()
	worker, db, _ := newFencedPersistenceWorker(t)
	api := worker.Api.(*model.Api)
	require.NoError(t, db.AutoMigrate(&model.ReplayJob{}, &model.ReplayItem{}, &model.ReplayBudget{}, &model.ReplayReceipt{}, &model.ReplayCutoff{}))
	require.NoError(t, api.ActivateReplay(t.Context(), 1, []model.ReplayCutoff{{Route: "inbound-events", Generation: 1, LastSequence: 1}}))
	ctx := core.WithTenant(t.Context(), "acme")
	_, err := api.SubmitReplay(ctx, model.ReplayJob{RequestID: "request", Actor: "operator"}, []model.ReplayItem{
		{FailureID: "failure", Status: model.ReplayPending},
	})
	require.NoError(t, err)
	item, _, err := api.ClaimReplayItem(ctx)
	require.NoError(t, err)
	require.NotNil(t, item)
	at := time.Now().UTC()
	event := batchEvent(1, false, at)
	event.DeviceIncarnation, event.RecoverySource = 7, "inbound-events:1:2:0"
	row := model.FailedEventRecord{
		TenantScoped: rdb.TenantScoped{TenantId: "acme"}, RecordSeq: 42, OccurredTime: at,
	}
	replay := &FailedReplay{
		API: api, Instance: "inst", Activation: 1,
		DeviceLock: func(ctx context.Context, _ string, run func(context.Context) error) error { return run(ctx) },
		Read: func(context.Context, uint64) (messaging.StoredMessage, error) {
			return messaging.StoredMessage{Subject: "inst.acme.failed-events", Sequence: 42, Time: at}, nil
		},
		Resolve: func(context.Context, resolvedevent.ReplayResolveRequest) (resolvedevent.ReplayResolveResponse, error) {
			return resolvedevent.ReplayResolveResponse{Device: resolvedevent.ReplayDevice{
				Token: event.SourceDeviceToken, Incarnation: event.DeviceIncarnation,
			}}, nil
		},
	}
	return replay, ctx, *item, event, row
}

func TestReplayCommitRollsBackEventWhenSettlementLoses(t *testing.T) {
	replay, ctx, item, event, row := newReplayCommitFixture(t)
	stale := item
	stale.Generation--
	require.NoError(t, replay.commitItem(ctx, "acme", stale, &event, &row))
	require.Zero(t, tenantEvents(t, replay.API.RDB.Database, "acme"), "an event from a lost settlement must roll back")

	require.NoError(t, replay.commitItem(ctx, "acme", item, &event, &row))
	require.EqualValues(t, 1, tenantEvents(t, replay.API.RDB.Database, "acme"))
	_, outcomes, err := replay.API.ReplayStatus(ctx, item.JobID)
	require.NoError(t, err)
	require.Equal(t, model.ReplayReplayed, outcomes[0].Status)
}

// A pod that starts with replay off may store the same source without a receipt, so an item
// prepared before that is refused in the transaction that would have written it.
func TestReplayCommitRefusesAClosedActivation(t *testing.T) {
	replay, ctx, item, event, row := newReplayCommitFixture(t)
	require.NoError(t, replay.API.CloseReplayActivations(ctx))
	require.NoError(t, replay.commitItem(ctx, "acme", item, &event, &row))
	require.Zero(t, tenantEvents(t, replay.API.RDB.Database, "acme"))
	_, outcomes, err := replay.API.ReplayStatus(ctx, item.JobID)
	require.NoError(t, err)
	require.Equal(t, model.ReplayNotReplayable, outcomes[0].Status)
	require.Equal(t, "SOURCE_COVERAGE_UNVERIFIED", outcomes[0].DetailCode)
}

func TestReplayDeduplicatesBrokerAuthenticatedDelivery(t *testing.T) {
	worker, db, _ := newFencedPersistenceWorker(t)
	worker.replayEnabled = true
	require.NoError(t, db.AutoMigrate(&model.ReplayReceipt{}, &model.ReplayBudget{}))
	ctx := core.WithTenant(t.Context(), "acme")
	live := batchEvent(1, true, batchT0)
	broker := resolvedevent.PrincipalKind_BROKER_TOPIC_ASSERTED
	live.SenderPrincipalKind = &broker
	_, err := worker.PersistEvent(ctx, live)
	require.NoError(t, err)
	liveParent, err := worker.baseEvent(ctx, live)
	require.NoError(t, err)

	direct := resolvedevent.PrincipalKind_DEVICE_DIRECT
	replay := live
	replay.DeviceIncarnation, replay.SenderPrincipalKind = 7, &direct
	replay.RecoverySource = "inbound-events:1:2:0"
	var outcome string
	require.NoError(t, worker.Api.PersistInTx(ctx, func(tx *gorm.DB) error {
		outcome, err = worker.replayWrite(ctx, tx, replay)
		return err
	}))
	require.Equal(t, model.ReplayDuplicate, outcome)
	var ids [][]byte
	require.NoError(t, db.WithContext(ctx).Model(&model.Event{}).Pluck("event_id", &ids).Error)
	require.Equal(t, [][]byte{liveParent.EventId}, ids)
	replayParent, err := worker.baseEvent(ctx, replay)
	require.NoError(t, err)
	require.Equal(t, liveParent.EventId, replayParent.EventId)
}

func TestReplayEmptySelectionKeepsItsRequestID(t *testing.T) {
	api := newFailedStore(t).Api
	require.NoError(t, api.RDB.Database.AutoMigrate(&model.ReplayJob{}, &model.ReplayItem{}, &model.ReplayBudget{}))
	ctx := core.WithTenant(t.Context(), "acme")
	replay := FailedReplay{API: api}
	selection := ReplaySelection{Limit: 1}
	job := model.ReplayJob{RequestID: "request", Selectors: "first selection", Actor: "operator"}
	first, items, err := replay.Submit(ctx, selection, job, false)
	require.NoError(t, err)
	require.Empty(t, items)

	inserted, err := api.InsertFailedEventRecord(ctx, &model.FailedEventRecord{
		RecordSeq: 17, SourceArea: "device-management", DeviceToken: "sensor", OccurredTime: time.Now().UTC(),
	})
	require.NoError(t, err)
	require.True(t, inserted)
	retry, items, err := replay.Submit(ctx, selection, job, false)
	require.NoError(t, err)
	require.Empty(t, items, "a newly arrived failure must not enter the original job")
	require.NotEmpty(t, first.ID)
	require.Equal(t, first.ID, retry.ID)
}

// A message and its replay meet in either order, also when the device's profile changed in
// between and gave the same reading another event ID.
func TestAReplayAndALateDeliveryStoreOneReading(t *testing.T) {
	unit := "kPa"
	for _, name := range []string{"replay first", "delivery first"} {
		t.Run(name, func(t *testing.T) {
			replay, ctx, item, event, row := newReplayCommitFixture(t)
			broker := resolvedevent.PrincipalKind_BROKER_TOPIC_ASSERTED
			event.SenderPrincipalKind = &broker
			event.ProcessedTime = event.OccurredTime.Add(time.Millisecond)
			live := event
			live.Payload = &resolvedevent.ResolvedMeasurementsPayload{Entries: []resolvedevent.ResolvedMeasurementsEntry{{
				OccurredTime: event.OccurredTime,
				Entries:      slices.Clone(event.Payload.(*resolvedevent.ResolvedMeasurementsPayload).Entries[0].Entries)}}}
			live.Payload.(*resolvedevent.ResolvedMeasurementsPayload).Entries[0].Entries[0].Unit = &unit
			worker := &EventPersistenceWorker{Api: replay.API, replayEnabled: true}
			deliver := func() {
				require.NoError(t, writeTracked(t, worker, []pendingEvent{{ctx: ctx, tenant: "acme", event: &live}}))
				_, err := worker.PersistEvent(ctx, live)
				require.NoError(t, err)
			}
			want := model.ReplayReplayed
			if name == "delivery first" {
				deliver()
				want = model.ReplayDuplicate
			}
			require.NoError(t, replay.commitItem(ctx, "acme", item, &event, &row))
			_, outcomes, err := replay.API.ReplayStatus(ctx, item.JobID)
			require.NoError(t, err)
			require.Equal(t, want, outcomes[0].Status)
			deliver()
			require.EqualValues(t, 1, tenantEvents(t, replay.API.RDB.Database, "acme"))
		})
	}
}

// A long device report is cut into several messages with one time and one receipt time. One of
// them being stored does not mean the others are.
func TestAReplayDoesNotTakeAnotherPieceForItself(t *testing.T) {
	replay, ctx, item, event, row := newReplayCommitFixture(t)
	event.ProcessedTime = event.OccurredTime
	other := event
	other.RecoverySource = "inbound-events:1:3:0"
	entries := slices.Clone(event.Payload.(*resolvedevent.ResolvedMeasurementsPayload).Entries[0].Entries)
	for i := range entries {
		entries[i].Name = "another-" + entries[i].Name
	}
	other.Payload = &resolvedevent.ResolvedMeasurementsPayload{Entries: []resolvedevent.ResolvedMeasurementsEntry{{
		OccurredTime: event.OccurredTime, Entries: entries}}}
	worker := &EventPersistenceWorker{Api: replay.API, replayEnabled: true}
	_, err := worker.PersistEvent(ctx, other)
	require.NoError(t, err)
	require.NoError(t, replay.commitItem(ctx, "acme", item, &event, &row))
	_, outcomes, err := replay.API.ReplayStatus(ctx, item.JobID)
	require.NoError(t, err)
	require.Equal(t, model.ReplayReplayed, outcomes[0].Status, outcomes[0].DetailCode)
	require.EqualValues(t, 2, tenantEvents(t, replay.API.RDB.Database, "acme"))
}

// Another piece of the same report shares its times. Replay answers "duplicate" only when
// everything this event says is stored; a part of it, or another value, is refused and nothing
// is written.
func TestAReplayComparesWhatIsStoredWithWhatItWouldStore(t *testing.T) {
	reading := func(name, value string) resolvedevent.ResolvedMeasurementEntry {
		return resolvedevent.ResolvedMeasurementEntry{Name: name, Value: value}
	}
	number := func(s string) *string { return &s }
	at := time.Now().UTC().Truncate(time.Microsecond)
	readings := func(entries ...resolvedevent.ResolvedMeasurementEntry) any {
		return &resolvedevent.ResolvedMeasurementsPayload{Entries: []resolvedevent.ResolvedMeasurementsEntry{{OccurredTime: at, Entries: entries}}}
	}
	position := func(when time.Time, lat string) any {
		return &resolvedevent.ResolvedLocationsPayload{Entries: []resolvedevent.ResolvedLocationEntry{{
			Latitude: number(lat), Longitude: number("2"), OccurredTime: when}}}
	}
	alert := func(kind, message string) any {
		return &resolvedevent.ResolvedAlertsPayload{Entries: []resolvedevent.ResolvedAlertEntry{{
			Type: kind, Level: 1, Message: message, OccurredTime: at}}}
	}
	for name, tc := range map[string]struct {
		kind           eventtype.EventType
		stored, replay any
		want           string
	}{
		"the same readings":               {eventtype.Measurement, readings(reading("a", "0.123456789012")), readings(reading("a", "0.123456789012")), model.ReplayDuplicate},
		"values the column keeps apart":   {eventtype.Measurement, readings(reading("a", "0")), readings(reading("a", "0.000000006")), model.ReplayNotReplayable},
		"values the column stores alike":  {eventtype.Measurement, readings(reading("a", "0.00000001")), readings(reading("a", "0.000000006")), model.ReplayDuplicate},
		"a half rounds away from zero":    {eventtype.Measurement, readings(reading("a", "-1.00000001")), readings(reading("a", "-1.000000005")), model.ReplayDuplicate},
		"zero has no sign":                {eventtype.Measurement, readings(reading("a", "0")), readings(reading("a", "-0.000000001")), model.ReplayDuplicate},
		"another value and a new reading": {eventtype.Measurement, readings(reading("a", "20")), readings(reading("a", "21"), reading("b", "5")), model.ReplayNotReplayable},
		"one of two readings":             {eventtype.Measurement, readings(reading("a", "20")), readings(reading("a", "20"), reading("b", "5")), model.ReplayNotReplayable},
		"more than this event":            {eventtype.Measurement, readings(reading("a", "20"), reading("b", "5")), readings(reading("a", "20")), model.ReplayDuplicate},
		"none of its readings":            {eventtype.Measurement, readings(reading("b", "5")), readings(reading("a", "20")), model.ReplayReplayed},
		"another alert":                   {eventtype.Alert, alert("door", "open"), alert("smoke", "high"), model.ReplayReplayed},
		"the same alert":                  {eventtype.Alert, alert("door", "open"), alert("door", "open"), model.ReplayDuplicate},
		"the alert says something else":   {eventtype.Alert, alert("door", "open"), alert("door", "forced"), model.ReplayNotReplayable},
		"a fix of another moment":         {eventtype.Location, position(at.Add(-time.Second), "1"), position(at, "1"), model.ReplayReplayed},
		"the same fix":                    {eventtype.Location, position(at, "1"), position(at, "1"), model.ReplayDuplicate},
		"another place at that moment":    {eventtype.Location, position(at, "1"), position(at, "3"), model.ReplayNotReplayable},
	} {
		t.Run(name, func(t *testing.T) {
			replay, ctx, item, event, row := newReplayCommitFixture(t)
			event.EventType, event.OccurredTime, event.ProcessedTime, event.Payload = tc.kind, at, at, tc.replay
			broker := resolvedevent.PrincipalKind_BROKER_TOPIC_ASSERTED
			event.SenderPrincipalKind = &broker
			other := event
			other.RecoverySource, other.Payload = "inbound-events:1:3:0", tc.stored
			worker := &EventPersistenceWorker{Api: replay.API, replayEnabled: true}
			_, err := worker.PersistEvent(ctx, other)
			require.NoError(t, err)
			require.NoError(t, replay.commitItem(ctx, "acme", item, &event, &row))
			_, outcomes, err := replay.API.ReplayStatus(ctx, item.JobID)
			require.NoError(t, err)
			require.Equal(t, tc.want, outcomes[0].Status, outcomes[0].DetailCode)
			want := int64(1)
			if tc.want == model.ReplayReplayed {
				want = 2
			}
			require.EqualValues(t, want, tenantEvents(t, replay.API.RDB.Database, "acme"))
			held, err := model.HasReplayReceipt(ctx, replay.API.RDB.DB(ctx), event.DeviceIncarnation, event.RecoverySource)
			require.NoError(t, err)
			require.Equal(t, tc.want != model.ReplayNotReplayable, held)
			if tc.want == model.ReplayNotReplayable {
				require.Equal(t, "PARTLY_STORED", outcomes[0].DetailCode)
			}
		})
	}
}

// One pass deletes a bounded batch, so a full one is followed by another at once.
func TestTheWorkerDeletesABacklogOfFinishedReplays(t *testing.T) {
	replay, ctx, _, _, _ := newReplayCommitFixture(t)
	db := replay.API.RDB.DB(ctx)
	old := time.Now().UTC().Add(-2 * model.ReplayReceiptRetention)
	for i := range 250 {
		id := fmt.Sprintf("old%d", i)
		require.NoError(t, db.Create(&model.ReplayJob{ID: id, RequestID: id, CreatedAt: old}).Error)
	}
	run, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		(&FailedReplay{API: replay.API}).Run(run)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	require.Eventually(t, func() bool {
		var left int64
		return db.Model(&model.ReplayJob{}).Where("id LIKE 'old%'").Count(&left).Error == nil && left == 0
	}, 10*time.Second, 50*time.Millisecond)
}
