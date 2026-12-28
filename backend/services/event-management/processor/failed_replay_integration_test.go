// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package processor

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/devicechain-io/dc-microservice/streams"
	natsserver "github.com/nats-io/nats-server/v2/server"
	nats "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestIntegrationReplayRacesNormalIngestAndOtherWorkers(t *testing.T) {
	mgr, _ := newFenceBenchManager(t, "itreplayrace", true)
	api := model.NewApi(mgr)
	for _, variant := range []string{"source", "exact", "alternate"} {
		t.Run(variant, func(t *testing.T) {
			tenant := fmt.Sprintf("race%d", time.Now().UnixNano())
			ctx := core.WithTenant(context.Background(), tenant)
			at := time.Now().UTC().Truncate(time.Microsecond)
			original, retry := batchEvent(1, variant == "alternate", at), batchEvent(1, variant == "alternate", at)
			anchor := []resolvedevent.ResolvedAnchor{{AnchorType: "asset", AnchorToken: "asset-1"}}
			original.Anchors, retry.Anchors = anchor, anchor
			if variant != "exact" {
				retry.Payload.(*resolvedevent.ResolvedMeasurementsPayload).Entries[0].Entries[0].Value = "42"
			}
			if variant == "source" {
				kind := resolvedevent.PrincipalKind_DEVICE_DIRECT
				original.RecoverySource, retry.RecoverySource = "inbound-events:1:2:0", "inbound-events:1:2:0"
				original.DeviceIncarnation, retry.DeviceIncarnation = 7, 7
				original.SenderPrincipalKind, retry.SenderPrincipalKind = &kind, &kind
			}
			worker := &EventPersistenceWorker{Api: api, replayEnabled: true}
			results := make(chan error, 3)
			var group sync.WaitGroup
			group.Go(func() {
				_, err := worker.PersistEvent(ctx, original)
				// Normal persistence's alternate-ID conflict is retried through its usual
				// probe on the next delivery.
				if err != nil && variant == "alternate" {
					_, err = worker.PersistEvent(ctx, original)
				}
				results <- err
			})
			for range 2 {
				group.Go(func() {
					results <- api.PersistInTx(ctx, func(tx *gorm.DB) error {
						_, err := worker.replayWrite(ctx, tx, retry)
						if variant != "exact" && errors.Is(err, errReplayPartlyStored) {
							return nil // the delivery won, with the value before the change
						}
						return err
					})
				})
			}
			group.Wait()
			close(results)
			for err := range results {
				require.NoError(t, err)
			}
			require.EqualValues(t, 1, tenantEvents(t, mgr.Database, tenant))
			var measurements, anchors int64
			require.NoError(t, mgr.DB(ctx).Model(&model.MeasurementEvent{}).Count(&measurements).Error)
			require.NoError(t, mgr.DB(ctx).Model(&model.EventAnchor{}).Count(&anchors).Error)
			// The fixture event carries three readings (temperature, humidity, pressure) once.
			require.EqualValues(t, 3, measurements)
			require.EqualValues(t, 1, anchors)
		})
	}
}

// The tenant's first replay meets a delivery whose transaction is still open, after a profile
// change that gave the same reading another event ID. The replay must wait for it. The tenant has
// no replay row of any kind yet.
func TestIntegrationFirstReplayWaitsForAnOpenDelivery(t *testing.T) {
	mgr, _ := newFenceBenchManager(t, "itreplayfirst", true)
	api := model.NewApi(mgr)
	for _, path := range []string{"grouped", "one by one"} {
		t.Run(path, func(t *testing.T) {
			tenant := fmt.Sprintf("first%d", time.Now().UnixNano())
			ctx := core.WithTenant(context.Background(), tenant)
			at := time.Now().UTC().Truncate(time.Microsecond)
			kind, unit := resolvedevent.PrincipalKind_BROKER_TOPIC_ASSERTED, "kPa"
			live, replayed := batchEvent(1, false, at), batchEvent(1, false, at)
			for _, e := range []*resolvedevent.ResolvedEvent{&live, &replayed} {
				e.ProcessedTime, e.RecoverySource, e.DeviceIncarnation, e.SenderPrincipalKind = at, "inbound-events:1:2:0", 7, &kind
				// More digits than the column keeps: the stored value is compared as it was rounded.
				e.Payload.(*resolvedevent.ResolvedMeasurementsPayload).Entries[0].Entries[0].Value = "0.123456789012"
			}
			replayed.Payload.(*resolvedevent.ResolvedMeasurementsPayload).Entries[0].Entries[0].Unit = &unit
			worker := &EventPersistenceWorker{Api: api, replayEnabled: true}
			batch := []pendingEvent{{ctx: ctx, tenant: tenant, event: &live}}
			written, commit := make(chan struct{}), make(chan struct{})
			delivery, replay := make(chan error, 1), make(chan error, 1)
			go func() {
				delivery <- api.PersistInTx(ctx, func(tx *gorm.DB) error {
					write := worker.writeGrouped
					if path != "grouped" {
						write = worker.writeEach
					}
					_, err := write(tx, batch)
					close(written)
					<-commit
					return err
				})
			}()
			<-written
			var outcome string
			go func() {
				replay <- api.PersistInTx(ctx, func(tx *gorm.DB) (err error) {
					outcome, err = worker.replayWrite(ctx, tx, replayed)
					return err
				})
			}()
			// Either the replay is seen waiting for the lock, or it has wrongly finished.
			waiting := func() bool {
				var n int64
				require.NoError(t, mgr.DB(core.WithSystemContext(ctx)).Raw(
					"SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND NOT granted").Scan(&n).Error)
				return n > 0
			}
			require.Eventually(t, func() bool { return len(replay) == 1 || waiting() }, 10*time.Second, 10*time.Millisecond)
			close(commit)
			require.NoError(t, <-delivery)
			require.NoError(t, <-replay)
			require.Equal(t, model.ReplayDuplicate, outcome)
			require.EqualValues(t, 1, tenantEvents(t, mgr.Database, tenant))
		})
	}
}

func TestIntegrationReplayRollsBackReceiptAndSettlesAfterRestart(t *testing.T) {
	mgr, _ := newFenceBenchManager(t, "itreplayrollback", true)
	api := model.NewApi(mgr)
	tenant := fmt.Sprintf("rollback%d", time.Now().UnixNano())
	ctx := core.WithTenant(context.Background(), tenant)
	original := batchEvent(1, false, time.Now().UTC().Truncate(time.Microsecond))
	kind := resolvedevent.PrincipalKind_DEVICE_DIRECT
	original.RecoverySource, original.DeviceIncarnation, original.SenderPrincipalKind = "inbound-events:1:2:0", 7, &kind
	worker := &EventPersistenceWorker{Api: api, replayEnabled: true}
	ddl := mgr.DB(core.WithSystemContext(ctx))
	require.NoError(t, ddl.Exec(fmt.Sprintf(
		"ALTER TABLE measurement_events ADD CONSTRAINT replay_rollback_test CHECK (tenant_id <> '%s')", tenant)).Error)
	t.Cleanup(func() {
		_ = ddl.Exec("ALTER TABLE measurement_events DROP CONSTRAINT IF EXISTS replay_rollback_test").Error
	})
	err := api.PersistInTx(ctx, func(tx *gorm.DB) error {
		_, err := worker.replayWrite(ctx, tx, original)
		return err
	})
	require.Error(t, err)
	require.Zero(t, tenantEvents(t, mgr.Database, tenant))
	require.NoError(t, ddl.Exec("ALTER TABLE measurement_events DROP CONSTRAINT replay_rollback_test").Error)
	found, err := model.HasReplayReceipt(ctx, mgr.DB(ctx), 7, original.RecoverySource)
	require.NoError(t, err)
	require.False(t, found)
	require.NoError(t, api.PersistInTx(ctx, func(tx *gorm.DB) error {
		outcome, err := worker.replayWrite(ctx, tx, original)
		require.Equal(t, model.ReplayReplayed, outcome)
		return err
	}))
	// No answer is required from the first worker. The next worker sees a durable
	// receipt even with its timestamp now outside the broker's dedup window.
	require.NoError(t, mgr.DB(ctx).Model(&model.ReplayReceipt{}).Where("incarnation = ?", 7).
		Update("created_at", time.Now().Add(-601*time.Second)).Error)
	restarted := &EventPersistenceWorker{Api: model.NewApi(mgr), replayEnabled: true}
	require.NoError(t, api.PersistInTx(ctx, func(tx *gorm.DB) error {
		outcome, err := restarted.replayWrite(ctx, tx, original)
		require.Equal(t, model.ReplayDuplicate, outcome)
		return err
	}))
}

func TestIntegrationReplayArchiveHoleLegacyAndRecreatedDevice(t *testing.T) {
	mgr, _ := newFenceBenchManager(t, "itreplayarchive", true)
	api := model.NewApi(mgr)
	tenant := fmt.Sprintf("archive%d", time.Now().UnixNano())
	ctx := core.WithTenant(context.Background(), tenant)
	server, err := natsserver.NewServer(&natsserver.Options{Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: t.TempDir()})
	require.NoError(t, err)
	go server.Start()
	t.Cleanup(server.Shutdown)
	require.True(t, server.ReadyForConnections(5*time.Second))
	conn, err := nats.Connect(server.ClientURL())
	require.NoError(t, err)
	t.Cleanup(conn.Close)
	js, err := conn.JetStream()
	require.NoError(t, err)
	subject := messaging.ScopedSubject("inst", tenant, streams.FailedEvents)
	_, err = js.AddStream(&nats.StreamConfig{Name: "archive", Subjects: []string{subject}})
	require.NoError(t, err)
	p := &resolvedevent.PFailureProvenance{Stage: resolvedevent.FailureStage_PERSISTENCE}
	p.BindTarget(resolvedevent.PrincipalKind_DEVICE_DIRECT, "d", tenant, "d", 7)
	event := batchEvent(1, false, time.Now().UTC())
	event.SourceDeviceToken, event.DeviceIncarnation = "d", 7
	event.RecoverySource = "inbound-events:1:2:0"
	body, err := resolvedevent.MarshalResolvedEvent(&event)
	require.NoError(t, err)
	failure := resolvedevent.NewFailedEvent(uint(resolvedevent.FailureReason_ApiCallFailed), "event-management", "", errors.New("private"), body)
	failure.Provenance = p
	wire, err := resolvedevent.MarshalFailedEvent(failure)
	require.NoError(t, err)
	appendFailure := func(provenance *resolvedevent.PFailureProvenance) model.FailedEventRecord {
		ack, err := js.Publish(subject, wire)
		require.NoError(t, err)
		raw, err := js.GetMsg("archive", ack.Sequence)
		require.NoError(t, err)
		row := model.FailedEventRecord{OccurredTime: raw.Time, RecordSeq: int64(ack.Sequence),
			SourceArea: "event-management", Reason: int32(failure.Reason), PayloadRetained: true}
		indexProvenance(&row, provenance, tenant)
		_, err = api.InsertFailedEventRecord(ctx, &row)
		require.NoError(t, err)
		return row
	}
	eligible, legacy := appendFailure(p), appendFailure(nil)
	current := uint64(7)
	replay := FailedReplay{API: api, Instance: "inst",
		Activation: time.Now().UnixNano(),
		SourceHeads: func(context.Context) ([]messaging.ReplaySourceHead, error) {
			return []messaging.ReplaySourceHead{{Route: streams.InboundEvents, Generation: 1, LastSequence: 1}}, nil
		},
		Read: func(ctx context.Context, seq uint64) (messaging.StoredMessage, error) {
			raw, err := js.GetMsg("archive", seq, nats.Context(ctx))
			if err != nil {
				return messaging.StoredMessage{}, err
			}
			return messaging.StoredMessage{Subject: raw.Subject, Sequence: raw.Sequence, Time: raw.Time, Value: raw.Data}, nil
		},
		Resolve: func(context.Context, resolvedevent.ReplayResolveRequest) (resolvedevent.ReplayResolveResponse, error) {
			return resolvedevent.ReplayResolveResponse{Device: resolvedevent.ReplayDevice{Token: "d", Incarnation: current}}, nil
		},
	}
	require.NoError(t, replay.RecordSourceCoverage(ctx))
	selection := ReplaySelection{IDs: []string{eligible.RowID, legacy.RowID}, Limit: 2}
	_, preview, err := replay.Submit(ctx, selection, model.ReplayJob{}, true)
	require.NoError(t, err)
	require.Equal(t, model.ReplayWouldReplay, preview[0].Status)
	require.Equal(t, model.ReplayNotReplayable, preview[1].Status)

	current = 8
	item, _ := replay.prepare(ctx, eligible, model.ReplayItem{}, false)
	require.Equal(t, "INCARNATION_MISMATCH", item.DetailCode)
	current = 7
	require.NoError(t, js.DeleteMsg("archive", uint64(eligible.RecordSeq)))
	item, _ = replay.prepare(ctx, eligible, model.ReplayItem{}, false)
	require.Equal(t, model.ReplayPayloadGone, item.Status)
	require.Zero(t, tenantEvents(t, mgr.Database, tenant))
}

func TestIntegrationReplayWorkerPrunesOnlyExpiredReceipts(t *testing.T) {
	mgr, _ := newFenceBenchManager(t, "itreplayretention", true)
	api := model.NewApi(mgr)
	tenant := fmt.Sprintf("retention%d", time.Now().UnixNano())
	ctx := core.WithTenant(context.Background(), tenant)
	const oldSource = "inbound-events:1:2:0"
	const recentSource = "inbound-events:1:3:0"
	for source, age := range map[string]time.Duration{oldSource: 120 * 24 * time.Hour, recentSource: time.Minute} {
		claimed, err := model.ClaimReplayReceipt(ctx, mgr.DB(ctx), 7, source, time.Now().UTC().Add(-age))
		require.NoError(t, err)
		require.True(t, claimed)
	}
	require.NoError(t, mgr.DB(ctx).Create(&model.ReplayJob{ID: tenant, RequestID: "old", Actor: "a", CreatedAt: time.Now().Add(-120 * 24 * time.Hour)}).Error)
	require.NoError(t, mgr.DB(ctx).Create(&model.ReplayItem{JobID: tenant, Status: model.ReplayReplayed}).Error)
	replay := FailedReplay{API: api}
	run, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		replay.Run(run)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	require.Eventually(t, func() bool {
		found, err := model.HasReplayReceipt(ctx, mgr.DB(ctx), 7, oldSource)
		var left int64
		jobs := mgr.DB(ctx).Model(&model.ReplayItem{}).Count(&left).Error
		return err == nil && jobs == nil && !found && left == 0
	}, 5*time.Second, 50*time.Millisecond)
	found, err := model.HasReplayReceipt(ctx, mgr.DB(ctx), 7, recentSource)
	require.NoError(t, err)
	require.True(t, found)
}

func TestIntegrationReplayCannotRecoverAcrossUntrackedDelivery(t *testing.T) {
	mgr, _ := newFenceBenchManager(t, "itreplayuntracked", true)
	api := model.NewApi(mgr)
	tenant := fmt.Sprintf("untracked%d", time.Now().UnixNano())
	ctx := core.WithTenant(context.Background(), tenant)
	at := time.Now().UTC().Truncate(time.Microsecond)
	server, err := natsserver.NewServer(&natsserver.Options{Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: t.TempDir()})
	require.NoError(t, err)
	go server.Start()
	t.Cleanup(server.Shutdown)
	require.True(t, server.ReadyForConnections(5*time.Second))
	conn, err := nats.Connect(server.ClientURL())
	require.NoError(t, err)
	t.Cleanup(conn.Close)
	js, err := conn.JetStream()
	require.NoError(t, err)
	sourceSubject := messaging.ScopedSubject("inst", tenant, streams.InboundEvents)
	stream, err := js.AddStream(&nats.StreamConfig{Name: "inbound", Subjects: []string{sourceSubject}})
	require.NoError(t, err)
	delivery, err := js.Publish(sourceSubject, []byte("in-flight source"))
	require.NoError(t, err)
	original := batchEvent(1, false, at)
	original.SourceDeviceToken, original.DeviceIncarnation = "d", 7
	worker := &EventPersistenceWorker{Api: api, replayEnabled: true}
	_, err = worker.PersistEvent(ctx, original)
	require.NoError(t, err)

	// The same delivery failed after tracking was turned on. A repaired decoder
	// changes the output, so canonical event identity alone cannot detect the repeat.
	changed := batchEvent(1, false, at)
	changed.SourceDeviceToken, changed.DeviceIncarnation = "d", 7
	changed.RecoverySource = messaging.ReplaySource(messaging.Message{
		StreamGeneration: stream.Created,
		StreamSeq:        delivery.Sequence,
	}, streams.InboundEvents)
	require.NotEmpty(t, changed.RecoverySource)
	changed.Payload.(*resolvedevent.ResolvedMeasurementsPayload).Entries[0].Entries[0].Value = "42"
	payload, err := resolvedevent.MarshalResolvedEvent(&changed)
	require.NoError(t, err)
	provenance := &resolvedevent.PFailureProvenance{Stage: resolvedevent.FailureStage_PERSISTENCE}
	provenance.BindTarget(resolvedevent.PrincipalKind_DEVICE_DIRECT, "d", tenant, "d", 7)
	failure := resolvedevent.NewFailedEvent(uint(resolvedevent.FailureReason_ApiCallFailed),
		"event-management", "", errors.New("storage temporarily unavailable"), payload)
	failure.Provenance = provenance
	wire, err := resolvedevent.MarshalFailedEvent(failure)
	require.NoError(t, err)
	row := model.FailedEventRecord{OccurredTime: at, RecordSeq: 42, SourceArea: "event-management",
		Reason: int32(failure.Reason), PayloadRetained: true}
	row.TenantId = tenant
	indexProvenance(&row, provenance, tenant)
	replay := FailedReplay{
		API: api, Instance: "inst",
		Activation: time.Now().UnixNano(),
		SourceHeads: func(ctx context.Context) ([]messaging.ReplaySourceHead, error) {
			info, err := js.StreamInfo(stream.Config.Name, nats.Context(ctx))
			if err != nil {
				return nil, err
			}
			return []messaging.ReplaySourceHead{{
				Route: streams.InboundEvents, Generation: info.Created.UnixNano(), LastSequence: info.State.LastSeq,
			}}, nil
		},
		Read: func(context.Context, uint64) (messaging.StoredMessage, error) {
			return messaging.StoredMessage{
				Subject:  messaging.ScopedSubject("inst", tenant, streams.FailedEvents),
				Sequence: 42,
				Time:     at,
				Value:    wire,
			}, nil
		},
		Resolve: func(context.Context, resolvedevent.ReplayResolveRequest) (resolvedevent.ReplayResolveResponse, error) {
			return resolvedevent.ReplayResolveResponse{Device: resolvedevent.ReplayDevice{Token: "d", Incarnation: 7}}, nil
		},
	}
	require.NoError(t, replay.RecordSourceCoverage(ctx))
	item, prepared := replay.prepare(ctx, row, model.ReplayItem{}, false)
	require.Nil(t, prepared)
	require.Equal(t, model.ReplayNotReplayable, item.Status)
	require.Equal(t, "SOURCE_COVERAGE_UNVERIFIED", item.DetailCode)
	require.EqualValues(t, 1, tenantEvents(t, mgr.Database, tenant))
}

func TestIntegrationReplayRechecksDeviceWhileHoldingFence(t *testing.T) {
	mgr, _ := newFenceBenchManager(t, "itreplaydevicefence", true)
	api := model.NewApi(mgr)
	tenant := fmt.Sprintf("fence%d", time.Now().UnixNano())
	ctx := core.WithTenant(context.Background(), tenant)
	jobID, err := api.SubmitReplay(ctx, model.ReplayJob{RequestID: "request", Actor: "operator"}, []model.ReplayItem{
		{FailureID: "failure", Status: model.ReplayPending},
	})
	require.NoError(t, err)
	item, _, err := api.ClaimReplayItem(ctx)
	require.NoError(t, err)
	require.NotNil(t, item)

	at := time.Now().UTC().Truncate(time.Microsecond)
	row := model.FailedEventRecord{RecordSeq: 42, OccurredTime: at}
	row.TenantId = tenant
	event := batchEvent(1, false, at)
	event.SourceDeviceToken, event.DeviceIncarnation = "dev", 7
	event.RecoverySource = "inbound-events:1:2:0"
	direct := resolvedevent.PrincipalKind_DEVICE_DIRECT
	event.SenderPrincipalKind = &direct
	locked := false
	replay := FailedReplay{
		API: api, Instance: "inst", Activation: 1,
		DeviceLock: func(ctx context.Context, key string, run func(context.Context) error) error {
			require.Equal(t, messaging.ReplayDeviceLock(tenant, "dev"), key)
			locked = true
			defer func() { locked = false }()
			return run(ctx)
		},
		Read: func(context.Context, uint64) (messaging.StoredMessage, error) {
			return messaging.StoredMessage{
				Subject:  messaging.ScopedSubject("inst", tenant, streams.FailedEvents),
				Sequence: 42,
				Time:     at,
			}, nil
		},
		Resolve: func(context.Context, resolvedevent.ReplayResolveRequest) (resolvedevent.ReplayResolveResponse, error) {
			require.True(t, locked)
			return resolvedevent.ReplayResolveResponse{Detail: "DEVICE_DISABLED"}, nil
		},
	}
	require.NoError(t, replay.commitItem(ctx, tenant, *item, &event, &row))
	_, outcomes, err := api.ReplayStatus(ctx, jobID)
	require.NoError(t, err)
	require.Len(t, outcomes, 1)
	require.Equal(t, model.ReplayNotReplayable, outcomes[0].Status)
	require.Equal(t, "DEVICE_DISABLED", outcomes[0].DetailCode)
	require.Zero(t, tenantEvents(t, mgr.Database, tenant))
}
