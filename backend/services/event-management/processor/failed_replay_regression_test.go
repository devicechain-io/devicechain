// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventlimit"
	"github.com/devicechain-io/dc-microservice/governance"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth/permtest"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestReplayWaitsAtTenantLiveReadingCeiling(t *testing.T) {
	t.Run("exhausted by live traffic", func(t *testing.T) {
		testSharedIngestReadingBudget(t, 0, true, model.ReplayPending)
	})
	t.Run("live traffic shed", func(t *testing.T) {
		testSharedIngestReadingBudget(t, 3, false, model.ReplayPending)
	})
	t.Run("unused allowance", func(t *testing.T) {
		testSharedIngestReadingBudget(t, 0, false, model.ReplayReplayed)
	})
}

func testSharedIngestReadingBudget(t *testing.T, floor int, exhaust bool, want string) {
	t.Helper()
	worker, db, _ := newFencedPersistenceWorker(t)
	api := worker.Api.(*model.Api)
	require.NoError(t, db.AutoMigrate(&model.ReplayJob{}, &model.ReplayItem{}, &model.ReplayBudget{}, &model.ReplayQuotaAccount{}, &model.ReplayReceipt{}))
	ctx := core.WithTenant(t.Context(), "acme")
	id, err := api.SubmitReplay(ctx, model.ReplayJob{RequestID: "request", Actor: "operator"}, []model.ReplayItem{{
		FailureID: "failure", Status: model.ReplayPending,
	}})
	require.NoError(t, err)
	item, _, err := api.ClaimReplayItem(ctx)
	require.NoError(t, err)
	require.NotNil(t, item)
	event := batchEvent(1, false, batchT0)
	event.DeviceIncarnation = 7
	at := time.Now().UTC()
	record := model.FailedEventRecord{
		TenantScoped: rdb.TenantScoped{TenantId: "acme"}, RecordSeq: 42, OccurredTime: at,
	}
	ceiling := governance.ReadingCeiling(governance.ShedCeiling(
		core.StaticCeiling(0.001, 1),
		func() int { return floor },
		func(string) (int, bool) { return governance.DefaultShedPriority, true },
	))
	replay := FailedReplay{
		API: api, Instance: "inst", Ceiling: ceiling,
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
	if exhaust || floor > 0 {
		broker := permtest.Start(t, "inst")
		meter := FailedReplay{API: api, Ceiling: ceiling}
		store := startReadingAdmissionConnection(t, broker, "event-management")
		live := startReadingAdmissionConnection(t, broker, "event-sources")
		require.NoError(t, store.ServeIngestReadingAdmission(t.Context(), meter.AdmitLiveReadings))
		if exhaust {
			require.True(t, live.AdmitIngestReadings("acme", eventlimit.MaxReadingsPerEvent))
		}
		require.False(t, live.AdmitIngestReadings("acme", 1))
	}
	require.NoError(t, replay.commitItem(ctx, "acme", *item, &event, &record))
	_, items, err := api.ReplayStatus(ctx, id)
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, want, items[0].Status)
	if want == model.ReplayReplayed {
		require.EqualValues(t, 1, tenantEvents(t, db, "acme"))
	} else {
		require.Zero(t, tenantEvents(t, db, "acme"))
	}
}

func startReadingAdmissionConnection(t *testing.T, broker *permtest.Broker, area string) *messaging.NatsManager {
	t.Helper()
	ms := &core.Microservice{InstanceId: "inst", FunctionalArea: area, Readiness: core.NewReadinessGate()}
	ms.InstanceConfiguration.Infrastructure.Nats = broker.NatsConfiguration(area)
	nmgr := messaging.NewNatsManager(ms, core.NewNoOpLifecycleCallbacks(), nil)
	require.NoError(t, nmgr.Initialize(t.Context()))
	t.Cleanup(nmgr.Close)
	return nmgr
}

func TestReplayDeduplicatesBrokerAuthenticatedDelivery(t *testing.T) {
	worker, db, _ := newFencedPersistenceWorker(t)
	require.NoError(t, db.AutoMigrate(&model.ReplayReceipt{}))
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
	require.NoError(t, api.RDB.Database.AutoMigrate(&model.ReplayJob{}, &model.ReplayItem{}, &model.ReplayBudget{}, &model.ReplayQuotaAccount{}))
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
