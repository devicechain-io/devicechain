// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/devicechain-io/dc-microservice/streams"
	dctest "github.com/devicechain-io/dc-microservice/test"
	"github.com/nats-io/nats.go"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
)

func averagePair(t *testing.T, ep *EventPersistenceWorker, ctx context.Context) (resolvedevent.ResolvedEvent, resolvedevent.ResolvedEvent) {
	t.Helper()
	parent := fenceCostMeasurement("same", time.Now().UTC().Truncate(time.Microsecond), 1)
	base, err := ep.baseEvent(ctx, parent)
	require.NoError(t, err)
	avg := parent
	avg.AverageOf = &resolvedevent.PAverageOf{EventId: base.EventId, StreamSeq: 50}
	avg.Payload = &resolvedevent.ResolvedMeasurementsPayload{Entries: []resolvedevent.ResolvedMeasurementsEntry{{
		OccurredTime: parent.OccurredTime.Add(-time.Minute),
		Entries:      []resolvedevent.ResolvedMeasurementEntry{{Name: "mean", Value: "22.5", Derived: true}},
	}}}
	return parent, avg
}

func deliverAverage(t *testing.T, w *averageWriter, ev resolvedevent.ResolvedEvent, tenant string, attempt int) int {
	t.Helper()
	data, err := resolvedevent.MarshalResolvedEvent(&ev)
	require.NoError(t, err)
	ack := &stubAck{}
	msg := messaging.NewConsumedMessage(messaging.ScopedSubject("instance1", tenant, streams.CalculatedAverages), data, attempt, nil, ack)
	w.handle(t.Context(), msg)
	return ack.acked
}

func TestAverageWaitsForParent(t *testing.T) {
	ep, db, _ := newFencedPersistenceWorker(t)
	ctx := core.WithTenant(t.Context(), fenceCostTenant)
	parent, avg := averagePair(t, ep, ctx)
	w := averageWriter{api: ep.Api, missing: prometheus.NewCounter(prometheus.CounterOpts{Name: "missing"}),
		floor: func(context.Context, string) (uint64, error) { return 49, nil }}
	require.Zero(t, deliverAverage(t, &w, avg, fenceCostTenant, 1), "still in flight")
	events, readings, _ := rowCounts(t, db)
	require.Zero(t, events)
	require.Zero(t, readings)

	_, err := ep.PersistEvent(ctx, parent)
	require.NoError(t, err)
	for delivery := 2; delivery <= 3; delivery++ {
		require.Equal(t, 1, deliverAverage(t, &w, avg, fenceCostTenant, delivery))
	}
	events, readings, anchors := rowCounts(t, db)
	require.EqualValues(t, 1, events)
	require.EqualValues(t, 4, readings)
	require.EqualValues(t, 1, anchors)
	var row model.MeasurementEvent
	require.NoError(t, sysDB(db).Where("name = ?", "mean").Take(&row).Error)
	require.Equal(t, avg.AverageOf.EventId, row.EventId)
	require.Equal(t, 22.5, row.Value.Float64)
	require.True(t, row.OccurredTime.Equal(parent.OccurredTime.Add(-time.Minute)))
}

func TestAverageSkippedParentIgnoresAlternateID(t *testing.T) {
	ep, db, _ := newFencedPersistenceWorker(t)
	ctx := core.WithTenant(t.Context(), fenceCostTenant)
	parent, avg := averagePair(t, ep, ctx)
	other := fenceCostMeasurement("same", parent.OccurredTime, 0)
	other.Payload.(*resolvedevent.ResolvedMeasurementsPayload).Entries[0].Entries[0].Value = "99"
	for _, ev := range []resolvedevent.ResolvedEvent{other, parent} {
		_, err := ep.PersistEvent(ctx, ev)
		require.NoError(t, err)
	}
	missing := prometheus.NewCounter(prometheus.CounterOpts{Name: "missing"})
	w := averageWriter{api: ep.Api, missing: missing, floor: func(context.Context, string) (uint64, error) { return 50, nil }}
	require.Equal(t, 1, deliverAverage(t, &w, avg, fenceCostTenant, 1))
	events, readings, _ := rowCounts(t, db)
	require.EqualValues(t, 1, events)
	require.EqualValues(t, 3, readings)
	require.EqualValues(t, 1, testutil.ToFloat64(missing))
}

func TestAverageTenantFence(t *testing.T) {
	ep, db, _ := newFencedPersistenceWorker(t)
	ctx := core.WithTenant(t.Context(), fenceCostTenant)
	parent, avg := averagePair(t, ep, ctx)
	_, err := ep.PersistEvent(ctx, parent)
	require.NoError(t, err)
	w := averageWriter{api: ep.Api, floor: func(context.Context, string) (uint64, error) { return 0, nil }}
	require.Zero(t, deliverAverage(t, &w, avg, "other", 1), "another tenant's parent is invisible")
	plantFence(t, db, fenceCostTenant)
	require.Equal(t, 1, deliverAverage(t, &w, avg, fenceCostTenant, 1))
	// Even once the sweep removes the parent, an erased tenant settles immediately.
	require.NoError(t, db.WithContext(ctx).Where("event_id = ?", avg.AverageOf.EventId).Delete(&model.Event{}).Error)
	require.Equal(t, 1, deliverAverage(t, &w, avg, fenceCostTenant, 1))
	_, readings, _ := rowCounts(t, db)
	require.EqualValues(t, 3, readings)
}

func TestAverageParentCommitsDuringFloorRead(t *testing.T) {
	ep, db, _ := newFencedPersistenceWorker(t)
	ctx := core.WithTenant(t.Context(), fenceCostTenant)
	parent, avg := averagePair(t, ep, ctx)
	w := averageWriter{api: ep.Api, floor: func(_ context.Context, tenant string) (uint64, error) {
		require.Equal(t, fenceCostTenant, tenant)
		_, err := ep.PersistEvent(ctx, parent)
		return avg.AverageOf.StreamSeq, err
	}}
	require.Equal(t, 1, deliverAverage(t, &w, avg, fenceCostTenant, 1))
	_, readings, _ := rowCounts(t, db)
	require.EqualValues(t, 4, readings)
}

func TestAverageRedeliveryIsBounded(t *testing.T) {
	ep, db, _ := newFencedPersistenceWorker(t)
	_, avg := averagePair(t, ep, core.WithTenant(t.Context(), fenceCostTenant))
	w := averageWriter{api: ep.Api, floor: func(context.Context, string) (uint64, error) { return 0, nil }}
	require.Zero(t, deliverAverage(t, &w, avg, fenceCostTenant, messaging.MaxDeliver-1))
	require.Equal(t, 1, deliverAverage(t, &w, avg, fenceCostTenant, messaging.MaxDeliver))
	_, readings, _ := rowCounts(t, db)
	require.Zero(t, readings)
}

func TestAverageFloorExcludesUncommittedDeliveries(t *testing.T) {
	nc, err := nats.Connect(dctest.StartJetStream(t).ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	js, err := nc.JetStream()
	require.NoError(t, err)
	ms := &core.Microservice{InstanceId: "instance1", FunctionalArea: "event-management"}
	nmgr := &messaging.NatsManager{Microservice: ms}
	subject := messaging.ScopedSubject(ms.InstanceId, fenceCostTenant, streams.ResolvedEvents)
	name := messaging.StreamName(ms.InstanceId, streams.ResolvedEvents)
	_, err = js.AddStream(&nats.StreamConfig{Name: name, Subjects: []string{subject}})
	require.NoError(t, err)
	durable := messaging.ReaderDurableName(ms.InstanceId, ms.FunctionalArea, streams.ResolvedEvents)
	sub, err := js.PullSubscribe(subject, durable)
	require.NoError(t, err)
	_, err = js.Publish(subject, []byte("parent"))
	require.NoError(t, err)
	batch, err := sub.Fetch(1, nats.MaxWait(3*time.Second))
	require.NoError(t, err)
	floor := resolvedFloor(nmgr, js)
	seq, err := floor(t.Context(), fenceCostTenant)
	require.NoError(t, err)
	require.Zero(t, seq)
	require.NoError(t, batch[0].AckSync())
	seq, err = floor(t.Context(), fenceCostTenant)
	require.NoError(t, err)
	require.EqualValues(t, 1, seq)
}
