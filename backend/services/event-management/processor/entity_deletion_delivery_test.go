// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/deadletter"
	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/devicechain-io/dc-microservice/entityevent"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/streams"
	dctest "github.com/devicechain-io/dc-microservice/test"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestEntityDeletionBeforeWatermarkCommitSurvivesTokenReuse(t *testing.T) {
	worker, db, _ := newFencedPersistenceWorker(t)
	api := worker.Api.(*model.Api)
	ctx := context.Background()
	tenantCtx := core.WithTenant(ctx, fenceCostTenant)
	cutoff := batchT0
	seedAnchor := func(device string, processed time.Time) {
		event := model.Event{
			DeviceToken: device, EventType: eventtype.Measurement, Source: "mqtt",
			OccurredTime: cutoff.Add(-time.Hour), ProcessedTime: processed,
		}
		event.EventId = model.DeriveEventId(fenceCostTenant, &event, []byte(device))
		require.NoError(t, api.RDB.DB(tenantCtx).Create(&event).Error)
		require.NoError(t, api.CreateEventAnchors(tenantCtx, api.RDB.DB(tenantCtx), []*model.EventAnchor{{
			EventId: event.EventId, DeviceToken: device, EventType: event.EventType,
			OccurredTime: event.OccurredTime, AnchorType: "area", AnchorToken: "floor",
		}}))
	}
	seedAnchor("old-device", cutoff.Add(-time.Minute))

	var armFails atomic.Bool
	armFails.Store(true)
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register("test:fail-watermark-arm", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Model.(*model.EntityDeletionWatermark); ok && armFails.Load() {
			_ = tx.AddError(errors.New("watermark arm unavailable"))
		}
	}))

	var cleanupFails atomic.Bool
	cleanupFails.Store(true)
	require.NoError(t, db.Callback().Delete().Before("gorm:delete").Register("test:fail-anchor-cleanup", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Model.(*model.EventAnchor); ok && cleanupFails.Load() {
			_ = tx.AddError(errors.New("anchor cleanup unavailable"))
		}
	}))

	addr := dctest.StartJetStream(t).Addr().(*net.TCPAddr)
	const instance = "deletion-test"
	ms := &core.Microservice{InstanceId: instance, FunctionalArea: "event-management", Readiness: core.NewReadinessGate()}
	ms.Readiness.MarkReadyWithoutAuthSurface()
	ms.InstanceConfiguration.Infrastructure.Nats = config.NatsConfiguration{Hostname: addr.IP.String(), Port: uint32(addr.Port)}
	reg := prometheus.NewRegistry()
	ms.UseMetricsRegistry(reg)
	producer := deadletter.NewProducer(ms)
	require.True(t, producer.UseTenantGate(func(string) bool { return false }))
	var reader messaging.MessageReader
	nmgr := messaging.NewNatsManager(ms, core.NewNoOpLifecycleCallbacks(), func(n *messaging.NatsManager) error {
		var err error
		reader, err = n.NewReader(streams.EntityDeleted)
		return err
	})
	nmgr.RecordMaxDeliveries(deadletter.MaxDeliveryRecorder(producer))
	nmgr.SetAckWaitForTesting(t, 300*time.Millisecond)
	require.NoError(t, nmgr.Initialize(ctx))
	require.NoError(t, nmgr.Start(ctx))
	t.Cleanup(func() { require.NoError(t, nmgr.Stop(ctx)) })
	r := NewEntityAnchorReconciler(ms, reader, api, core.NewNoOpLifecycleCallbacks())
	require.NoError(t, r.Initialize(ctx))
	require.NoError(t, r.Start(ctx))
	t.Cleanup(func() { require.NoError(t, r.Stop(ctx)) })

	js, err := nmgr.Conn().JetStream()
	require.NoError(t, err)
	subject := messaging.ScopedSubject(instance, fenceCostTenant, streams.EntityDeleted)
	body, err := entityevent.MarshalEntityDeletedEvent(&entityevent.EntityDeletedEvent{
		EntityType: entity.TypeArea, EntityId: 1, EntityToken: "floor", DeletedTime: cutoff,
	})
	require.NoError(t, err)
	original, err := js.Publish(subject, body)
	require.NoError(t, err)

	// The last failed delivery must reach the broker recorder with its original bytes.
	letterSubject := messaging.ScopedSubject(instance, fenceCostTenant, streams.DeadLetters)
	letterStream := messaging.StreamName(instance, streams.DeadLetters)
	require.Eventually(t, func() bool {
		_, err := js.GetLastMsg(letterStream, letterSubject)
		return err == nil
	}, 10*time.Second, 25*time.Millisecond, "an uncommitted deletion must survive delivery exhaustion")
	record, err := js.GetLastMsg(letterStream, letterSubject)
	require.NoError(t, err)
	letter, err := deadletter.Unmarshal(record.Data)
	require.NoError(t, err)
	require.Equal(t, deadletter.KindControlFact, letter.Kind)
	require.Equal(t, deadletter.ReasonNoOutcome, letter.Reason)
	require.Equal(t, original.Sequence, letter.Sequence)
	require.Equal(t, body, letter.Payload)
	require.Zero(t, count(t, db, &model.EntityDeletionWatermark{}, ""), "the failed arm must roll back the upsert")

	// The original area is gone and its replacement now holds "floor". Both rows
	// remain until the saved deletion is replayed using its original receipt cutoff.
	seedAnchor("new-device", cutoff.Add(time.Minute))
	require.EqualValues(t, 2, count(t, db, &model.EventAnchor{}, ""))
	armFails.Store(false)
	replay, err := js.Publish(letter.Subject, letter.Payload)
	require.NoError(t, err)
	durable := messaging.DurableName(instance, ms.FunctionalArea, streams.EntityDeleted)
	require.Eventually(t, func() bool {
		info, err := js.ConsumerInfo(replay.Stream, durable)
		return err == nil && info.AckFloor.Stream == replay.Sequence
	}, 5*time.Second, 25*time.Millisecond, "the replay must be acknowledged")
	var watermark model.EntityDeletionWatermark
	require.NoError(t, api.RDB.DB(tenantCtx).Take(&watermark).Error)
	require.Equal(t, cutoff, watermark.DeletedTime)
	require.NotNil(t, watermark.ArmedAt)
	require.NotNil(t, watermark.ResweepAfter)
	require.EqualValues(t, 2, count(t, db, &model.EventAnchor{}, ""), "inline cleanup failed after the replay armed the watermark")

	cleanupFails.Store(false)
	require.NoError(t, api.RDB.DB(tenantCtx).Model(&model.EntityDeletionWatermark{}).
		Where("entity_type = ? AND entity_token = ?", "area", "floor").
		Update("resweep_after", time.Now().UTC().Add(-time.Minute)).Error)
	sweep := &EntityDeletionResweep{Api: api}
	require.NoError(t, sweep.runOnce(ctx))
	require.Zero(t, count(t, db, &model.EventAnchor{}, "device_token = ?", "old-device"))
	require.EqualValues(t, 1, count(t, db, &model.EventAnchor{}, "device_token = ?", "new-device"))

	families, err := reg.Gather()
	require.NoError(t, err)
	var lettered float64
	for _, family := range families {
		if !strings.HasSuffix(family.GetName(), "_max_delivery_records_total") {
			continue
		}
		for _, metric := range family.GetMetric() {
			for _, label := range metric.GetLabel() {
				if label.GetName() == "outcome" && label.GetValue() == string(messaging.MaxDeliveryLettered) {
					lettered += metric.GetCounter().GetValue()
				}
			}
		}
	}
	require.EqualValues(t, 1, lettered)
}
