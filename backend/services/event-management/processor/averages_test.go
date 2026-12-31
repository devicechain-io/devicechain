// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/devicechain-io/dc-microservice/storehold"
	"github.com/devicechain-io/dc-microservice/streams"
	dctest "github.com/devicechain-io/dc-microservice/test"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/nats-io/nats.go"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func oneGroup(string) (int, error) { return 0, nil }

// passed says that persistence settled the stream up to seq, with much more behind it.
func passed(seq uint64) func(context.Context, int) (resolvedPosition, error) {
	return func(context.Context, int) (resolvedPosition, error) { return resolvedPosition{seq, 1 << 40}, nil }
}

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
	require.Empty(t, w.handle(t.Context(), []messaging.Message{msg}))
	return ack.acked
}

// averageMessage is an average as delivered for the last time it may be.
func averageMessage(t testing.TB, ev resolvedevent.ResolvedEvent, tenant string, ack messaging.Acknowledger) messaging.Message {
	t.Helper()
	data, err := resolvedevent.MarshalResolvedEvent(&ev)
	require.NoError(t, err)
	return messaging.NewConsumedMessage(messaging.ScopedSubject("instance1", tenant, streams.CalculatedAverages),
		data, messaging.MaxDeliver, nil, ack)
}

// requireHeld hands w an average that has to wait, and returns it.
func requireHeld(t *testing.T, w *averageWriter, ev resolvedevent.ResolvedEvent, tenant string) []messaging.Message {
	t.Helper()
	ack := &stubAck{}
	held := w.handle(t.Context(), []messaging.Message{averageMessage(t, ev, tenant, ack)})
	require.Len(t, held, 1)
	require.Zero(t, ack.acked)
	return held
}

func TestAverageWaitsForParent(t *testing.T) {
	ep, db, _ := newFencedPersistenceWorker(t)
	ctx := core.WithTenant(t.Context(), fenceCostTenant)
	parent, avg := averagePair(t, ep, ctx)
	w := averageWriter{api: ep.Api, missing: prometheus.NewCounter(prometheus.CounterOpts{Name: "missing"}),
		group: oneGroup, reached: passed(49)}
	held := requireHeld(t, &w, avg, fenceCostTenant)
	events, readings, _ := rowCounts(t, db)
	require.Zero(t, events)
	require.Zero(t, readings)

	_, err := ep.PersistEvent(ctx, parent)
	require.NoError(t, err)
	require.Empty(t, w.handle(t.Context(), held), "stored on its last delivery")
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
	w := averageWriter{api: ep.Api, missing: missing, group: oneGroup, reached: passed(50)}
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
	w := averageWriter{api: ep.Api, group: oneGroup, reached: passed(0)}
	requireHeld(t, &w, avg, "other") // another tenant's parent is invisible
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
	w := averageWriter{api: ep.Api, group: oneGroup, reached: func(context.Context, int) (resolvedPosition, error) {
		_, err := ep.PersistEvent(ctx, parent)
		return resolvedPosition{avg.AverageOf.StreamSeq, avg.AverageOf.StreamSeq}, err
	}}
	require.Equal(t, 1, deliverAverage(t, &w, avg, fenceCostTenant, 1))
	_, readings, _ := rowCounts(t, db)
	require.EqualValues(t, 4, readings)
}

// After the resolved stream was deleted and made again its numbers start over. An average of a reading
// of its earlier life has nothing to wait for, and must not hold a place for ever.
func TestAverageOfAnEarlierStreamIsSettled(t *testing.T) {
	ep, _, _ := newFencedPersistenceWorker(t)
	_, avg := averagePair(t, ep, core.WithTenant(t.Context(), fenceCostTenant))
	missing := prometheus.NewCounter(prometheus.CounterOpts{Name: "missing"})
	last := avg.AverageOf.StreamSeq
	w := averageWriter{api: ep.Api, missing: missing, group: oneGroup,
		reached: func(context.Context, int) (resolvedPosition, error) { return resolvedPosition{3, last}, nil }}
	requireHeld(t, &w, avg, fenceCostTenant) // the newest message there is: still on its way
	last = 0                                 // made again, and nothing arrived since
	require.Equal(t, 1, deliverAverage(t, &w, avg, fenceCostTenant, 1))
	require.EqualValues(t, 1, testutil.ToFloat64(missing))
}

// The position is read once for a batch, however many tenants wait on it and even if it is stored
// one by one.
func TestAveragePositionIsReadOncePerGroup(t *testing.T) {
	ep, _, _ := newFencedPersistenceWorker(t)
	reads := map[int]int{}
	w := averageWriter{api: ep.Api, group: func(tenant string) (int, error) { return len(tenant) % 2, nil },
		reached: func(_ context.Context, group int) (resolvedPosition, error) {
			reads[group]++
			return resolvedPosition{}, nats.ErrTimeout
		}}
	var msgs []messaging.Message
	for _, tenant := range []string{"a", "b", "bb", "cc", "ccc"} {
		_, avg := averagePair(t, ep, core.WithTenant(t.Context(), tenant))
		msgs = append(msgs, averageMessage(t, avg, tenant, &stubAck{}))
	}
	require.Len(t, w.handle(t.Context(), msgs), len(msgs))
	require.Equal(t, map[int]int{0: 1, 1: 1}, reads)
}

// A broker that cannot name the persistence position leaves the average waiting too.
func TestAverageWaitsWhileThePositionIsUnknown(t *testing.T) {
	ep, _, _ := newFencedPersistenceWorker(t)
	_, avg := averagePair(t, ep, core.WithTenant(t.Context(), fenceCostTenant))
	w := averageWriter{api: ep.Api, group: oneGroup, reached: func(context.Context, int) (resolvedPosition, error) { return resolvedPosition{}, nats.ErrTimeout }}
	requireHeld(t, &w, avg, fenceCostTenant)
}

// One batch: the averages of two tenants with their readings are stored, one without its reading
// waits, an unreadable one is settled, and an erased tenant's does not keep the others out.
func TestAverageBatchSettlesEachOnItsOwn(t *testing.T) {
	ep, db, _ := newFencedPersistenceWorker(t)
	w := averageWriter{api: ep.Api, group: oneGroup, reached: passed(49)}
	var msgs []messaging.Message
	acks := map[string]*stubAck{}
	for _, tenant := range []string{"a", "b", "waits", "erased"} {
		ctx := core.WithTenant(t.Context(), tenant)
		parent, avg := averagePair(t, ep, ctx)
		if tenant != "waits" {
			_, err := ep.PersistEvent(ctx, parent)
			require.NoError(t, err)
		}
		acks[tenant] = &stubAck{}
		msgs = append(msgs, averageMessage(t, avg, tenant, acks[tenant]))
	}
	acks["bad"] = &stubAck{}
	msgs = append(msgs, messaging.NewConsumedMessage(messaging.ScopedSubject("instance1", "a", streams.CalculatedAverages), []byte("x"), 1, nil, acks["bad"]))
	plantFence(t, db, "erased")
	held := w.handle(t.Context(), msgs)
	require.Len(t, held, 1)
	require.Contains(t, held[0].Subject, ".waits.")
	for name, ack := range acks {
		require.Equal(t, name != "waits", ack.acked == 1, name)
	}
	var rows []model.MeasurementEvent
	require.NoError(t, sysDB(db).Where("name = ?", "mean").Find(&rows).Error)
	require.Len(t, rows, 2)
}

// The database refusing writes is not the message's fault; any other failure is bounded.
func TestAverageStoreFailures(t *testing.T) {
	ep, _, _ := newFencedPersistenceWorker(t)
	_, avg := averagePair(t, ep, core.WithTenant(t.Context(), fenceCostTenant))
	bad, full := errors.New("bad"), &pgconn.PgError{Code: "53100"}
	api := &failingAverageApi{EventManagementApi: ep.Api, errs: []error{bad, bad, full}}
	w := averageWriter{api: api, hold: &storehold.Holder{Name: "averages", Probe: func(context.Context) error { return nil }}}
	require.Zero(t, deliverAverage(t, &w, avg, fenceCostTenant, messaging.MaxDeliver-1))
	require.Equal(t, 1, deliverAverage(t, &w, avg, fenceCostTenant, messaging.MaxDeliver))
	requireHeld(t, &w, avg, fenceCostTenant)

	// Shutdown leaves the message to the next pod, even on its last delivery.
	stopped, cancel := context.WithCancel(t.Context())
	cancel()
	api.errs, w.hold = []error{context.Canceled}, nil
	ack := &stubAck{}
	require.Empty(t, w.handle(stopped, []messaging.Message{averageMessage(t, avg, fenceCostTenant, ack)}))
	require.Zero(t, ack.acked)
}

// failingAverageApi answers each write with the next error.
type failingAverageApi struct {
	model.EventManagementApi
	errs []error
}

func (f *failingAverageApi) PersistInTx(context.Context, func(*gorm.DB) error) error {
	err := f.errs[0]
	f.errs = f.errs[1:]
	return err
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
	reached := resolvedPositions(nmgr, func() *nats.Conn { return nc })
	pos, err := reached(t.Context(), 0)
	require.NoError(t, err)
	require.Equal(t, resolvedPosition{passed: 0, last: 1}, pos)
	require.NoError(t, batch[0].AckSync())
	pos, err = reached(t.Context(), 0)
	require.NoError(t, err)
	require.Equal(t, resolvedPosition{passed: 1, last: 1}, pos)
}
