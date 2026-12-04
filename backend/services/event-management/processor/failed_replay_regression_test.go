// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/governance"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/natsauth/permtest"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Replay spends only what observed live ingest leaves of the tenant's reading ceiling, and waits
// -- never live ingest -- when that is nothing or not known.
func TestReplayWaitsAtTenantLiveReadingCeiling(t *testing.T) {
	t.Run("live usage unknown", func(t *testing.T) {
		testSharedIngestReadingBudget(t, 0, liveUsage{}, model.ReplayPending)
	})
	t.Run("ceiling filled by live traffic", func(t *testing.T) {
		testSharedIngestReadingBudget(t, 0, liveUsage{rate: 0.001, known: true}, model.ReplayPending)
	})
	t.Run("live traffic shed", func(t *testing.T) {
		testSharedIngestReadingBudget(t, 3, liveUsage{known: true}, model.ReplayPending)
	})
	t.Run("headroom left", func(t *testing.T) {
		testSharedIngestReadingBudget(t, 0, liveUsage{known: true}, model.ReplayReplayed)
	})
}

type liveUsage struct {
	rate  float64
	known bool
}

func testSharedIngestReadingBudget(t *testing.T, floor int, live liveUsage, want string) {
	t.Helper()
	worker, db, _ := newFencedPersistenceWorker(t)
	api := worker.Api.(*model.Api)
	require.NoError(t, db.AutoMigrate(&model.ReplayJob{}, &model.ReplayItem{}, &model.ReplayBudget{}, &model.ReplayReceipt{}))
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
		LiveUsage:  func(string) (float64, bool) { return live.rate, live.known },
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

// Replay never spends more than the ceiling leaves once live traffic is counted: with live ingest
// using most of it, the readings replay commits over a stretch of time stay within the share live
// leaves, plus that share's burst.
func TestReplayStaysWithinTheCeilingUnderLiveLoad(t *testing.T) {
	ceiling := core.TenantCeiling{RatePerSecond: 100, Burst: 100, Source: core.CeilingStatic}
	for _, tc := range []struct {
		live   float64
		known  bool
		charge int
		wait   bool
		rate   float64
		burst  int
	}{
		{live: 0, known: false, charge: 1, wait: true},
		{live: 100, known: true, charge: 1, wait: true},
		{live: 150, known: true, charge: 1, wait: true},
		{live: 0, known: true, charge: 1, rate: 100, burst: 100},
		{live: 75, known: true, charge: 1, rate: 25, burst: 25},
		{live: 75, known: true, charge: 26, wait: true},
		{live: 75, known: true, charge: 25, rate: 25, burst: 25},
	} {
		rate, burst, wait := replayReadingAllowance(ceiling, tc.live, tc.known, tc.charge)
		require.Equal(t, tc.wait, wait, "%+v", tc)
		if !wait {
			require.InDelta(t, tc.rate, rate, 1e-9, "%+v", tc)
			require.Equal(t, tc.burst, burst, "%+v", tc)
			require.LessOrEqual(t, tc.live+rate, ceiling.RatePerSecond, "live plus replay exceeds the ceiling")
		}
	}

	// Through the shared row: with live traffic at 75/s, replay commits at most the 25/s left plus
	// the share's burst, however hard it tries.
	api := newFailedStore(t).Api
	require.NoError(t, api.RDB.Database.AutoMigrate(&model.ReplayBudget{}))
	ctx := core.WithTenant(t.Context(), "acme")
	spent, start := 0, time.Now()
	for round := 0; round < 3; round++ {
		if round > 0 {
			time.Sleep(time.Second)
		}
		for attempt := 0; attempt < 100; attempt++ {
			rate, burst, wait := replayReadingAllowance(ceiling, 75, true, 1)
			require.False(t, wait)
			require.NoError(t, api.PersistInTx(ctx, func(tx *gorm.DB) error {
				ok, err := model.DebitReplayReadings(ctx, tx, rate, burst, 1)
				if ok {
					spent++
				}
				return err
			}))
		}
	}
	limit := 25 + 25*time.Since(start).Seconds()
	require.LessOrEqual(t, float64(spent), limit, "replay spent more than live traffic left of the ceiling")
	require.Greater(t, spent, 25)
}

// The commit path spends at the share live traffic leaves, not at the whole ceiling: with half
// the ceiling in live use, the share's burst holds one three-reading event, so of two committed back to
// back the second waits.
func TestReplayCommitsDrawOnlyTheLiveHeadroom(t *testing.T) {
	worker, db, _ := newFencedPersistenceWorker(t)
	api := worker.Api.(*model.Api)
	require.NoError(t, db.AutoMigrate(&model.ReplayJob{}, &model.ReplayItem{}, &model.ReplayBudget{}, &model.ReplayReceipt{}))
	ctx := core.WithTenant(t.Context(), "acme")
	id, err := api.SubmitReplay(ctx, model.ReplayJob{RequestID: "request", Actor: "operator"}, []model.ReplayItem{
		{FailureID: "first", Status: model.ReplayPending}, {FailureID: "second", Status: model.ReplayPending},
	})
	require.NoError(t, err)
	at := time.Now().UTC()
	events := map[uint64]resolvedevent.ResolvedEvent{}
	for seq := uint64(42); seq <= 43; seq++ {
		event := batchEvent(int(seq), false, batchT0)
		event.DeviceIncarnation = 7
		events[seq] = event
	}
	replay := FailedReplay{
		API: api, Instance: "inst", Ceiling: core.StaticCeiling(6, 6),
		LiveUsage:  func(string) (float64, bool) { return 3, true },
		DeviceLock: func(ctx context.Context, _ string, run func(context.Context) error) error { return run(ctx) },
		Read: func(_ context.Context, seq uint64) (messaging.StoredMessage, error) {
			return messaging.StoredMessage{Subject: "inst.acme.failed-events", Sequence: seq, Time: at}, nil
		},
		Resolve: func(_ context.Context, req resolvedevent.ReplayResolveRequest) (resolvedevent.ReplayResolveResponse, error) {
			event := events[req.Archive.Sequence]
			return resolvedevent.ReplayResolveResponse{Device: resolvedevent.ReplayDevice{
				Token: event.SourceDeviceToken, Incarnation: event.DeviceIncarnation,
			}}, nil
		},
	}
	for seq := uint64(42); seq <= 43; seq++ {
		item, _, err := api.ClaimReplayItem(ctx)
		require.NoError(t, err)
		require.NotNil(t, item)
		event := events[seq]
		record := model.FailedEventRecord{TenantScoped: rdb.TenantScoped{TenantId: "acme"}, RecordSeq: int64(seq), OccurredTime: at}
		require.NoError(t, replay.commitItem(ctx, "acme", *item, &event, &record))
	}
	_, items, err := api.ReplayStatus(ctx, id)
	require.NoError(t, err)
	require.Len(t, items, 2)
	require.Equal(t, model.ReplayReplayed, items[0].Status)
	require.Equal(t, model.ReplayPending, items[1].Status, "the second reading exceeded what live traffic left")
	require.EqualValues(t, 1, tenantEvents(t, db, "acme"))
}

// The ingest areas' reports reach event-management over the broker under their own logins, with
// nothing on the ingest side waiting for an answer.
func TestIngestUsageReportsReachReplayOverTheBroker(t *testing.T) {
	broker := permtest.Start(t, "inst")
	store := startReadingAdmissionConnection(t, broker, "event-management")
	usage := messaging.NewIngestUsageTracker(messaging.IngestUsageWindow)
	_, err := store.SubscribeIngestUsage(func(report messaging.IngestUsageReport) { usage.Observe(report, time.Now()) })
	require.NoError(t, err)
	_, known := usage.Rate("acme", time.Now())
	require.False(t, known, "no report yet must read as unknown, not idle")
	for _, area := range []string{"event-sources", "lwm2m-ingest", "sparkplug-ingest"} {
		live := startReadingAdmissionConnection(t, broker, area)
		recorder := messaging.NewIngestUsageRecorder()
		recorder.Add("acme", 50)
		for _, report := range recorder.Reports(area) {
			data, err := json.Marshal(report)
			require.NoError(t, err)
			require.NoError(t, live.PublishIngestUsage(data))
		}
		require.NoError(t, live.Conn().Flush())
	}
	require.Eventually(t, func() bool {
		rate, known := usage.Rate("acme", time.Now())
		return known && rate == 150/messaging.IngestUsageWindow.Seconds()
	}, 5*time.Second, 10*time.Millisecond)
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
