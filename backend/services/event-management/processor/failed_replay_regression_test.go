// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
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
