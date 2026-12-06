// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"fmt"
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

func fixedReplayCeiling(version int64, rate float64, burst int) ReplayCeilingSource {
	return func(context.Context, string) model.ReplayQuotaCeiling {
		return model.ReplayQuotaCeiling{Version: version, RatePerSecond: rate, Burst: burst}
	}
}

func newReplayCommitFixture(t *testing.T) (*FailedReplay, context.Context, model.ReplayItem, resolvedevent.ResolvedEvent, model.FailedEventRecord) {
	t.Helper()
	worker, db, _ := newFencedPersistenceWorker(t)
	api := worker.Api.(*model.Api)
	require.NoError(t, db.AutoMigrate(&model.ReplayJob{}, &model.ReplayItem{}, &model.ReplayBudget{}, &model.ReplayQuotaAccount{}, &model.ReplayReceipt{}))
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
	event.DeviceIncarnation = 7
	row := model.FailedEventRecord{
		TenantScoped: rdb.TenantScoped{TenantId: "acme"}, RecordSeq: 42, OccurredTime: at,
	}
	replay := &FailedReplay{
		API: api, Instance: "inst", Ceiling: fixedReplayCeiling(1, 0.001, 512),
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

func TestReplayCommitRollsBackEventAndDebitWhenSettlementLoses(t *testing.T) {
	replay, ctx, item, event, row := newReplayCommitFixture(t)
	allowed, err := replay.AdmitLiveReadings(ctx, "acme", 1)
	require.NoError(t, err)
	require.True(t, allowed)
	before, err := replay.API.ReplayQuota(ctx)
	require.NoError(t, err)
	stale := item
	stale.Generation--
	require.NoError(t, replay.commitItem(ctx, "acme", stale, &event, &row))
	require.Zero(t, tenantEvents(t, replay.API.RDB.Database, "acme"), "an event from a lost settlement must roll back")
	after, err := replay.API.ReplayQuota(ctx)
	require.NoError(t, err)
	require.Equal(t, before, after, "the lost settlement must roll back the quota update too")

	require.NoError(t, replay.commitItem(ctx, "acme", item, &event, &row))
	require.EqualValues(t, 1, tenantEvents(t, replay.API.RDB.Database, "acme"))
	_, outcomes, err := replay.API.ReplayStatus(ctx, item.JobID)
	require.NoError(t, err)
	require.Equal(t, model.ReplayReplayed, outcomes[0].Status)
}

func TestReplayCommitPersistsBurstIncreaseWhileWaiting(t *testing.T) {
	replay, ctx, item, event, row := newReplayCommitFixture(t)
	replay.Ceiling = fixedReplayCeiling(1, 0.001, 256)
	allowed, err := replay.AdmitLiveReadings(ctx, "acme", 0)
	require.NoError(t, err)
	require.True(t, allowed)
	replay.Ceiling = fixedReplayCeiling(2, 2000, 512)
	sample := &event.Payload.(*resolvedevent.ResolvedMeasurementsPayload).Entries[0]
	for i := len(sample.Entries); i < 240; i++ {
		sample.Entries = append(sample.Entries, resolvedevent.ResolvedMeasurementEntry{Name: fmt.Sprintf("reading-%d", i), Value: "1"})
	}
	require.NoError(t, replay.commitItem(ctx, "acme", item, &event, &row))
	account, err := replay.API.ReplayQuota(ctx)
	require.NoError(t, err)
	require.Equal(t, 512.0, account.Burst, "a wait must persist the higher ceiling")
	require.Zero(t, tenantEvents(t, replay.API.RDB.Database, "acme"))
	_, outcomes, err := replay.API.ReplayStatus(ctx, item.JobID)
	require.NoError(t, err)
	require.Equal(t, model.ReplayPending, outcomes[0].Status)

	require.NoError(t, replay.API.RDB.DB(ctx).Model(&model.ReplayQuotaAccount{}).
		Where("tenant_id = ?", "acme").Update("refill_at", time.Now().Add(-time.Second)).Error)
	require.NoError(t, replay.commitItem(ctx, "acme", item, &event, &row))
	require.EqualValues(t, 1, tenantEvents(t, replay.API.RDB.Database, "acme"))
}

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
	governed := governance.ReadingCeiling(governance.ShedCeiling(
		core.StaticCeiling(0.001, 1),
		func() int { return floor },
		func(string) (int, bool) { return governance.DefaultShedPriority, true },
	))
	ceiling := func(_ context.Context, tenant string) model.ReplayQuotaCeiling {
		c := governed(tenant)
		return model.ReplayQuotaCeiling{Version: 1, RatePerSecond: c.RatePerSecond, Burst: c.Burst}
	}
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
	worker.replayEnabled = true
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
