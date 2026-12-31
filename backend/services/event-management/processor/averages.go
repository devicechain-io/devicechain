// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/devicechain-io/dc-microservice/storehold"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/nats-io/nats.go"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

// averageAttempt bounds one transaction, well inside the acknowledgement window.
const averageAttempt = messaging.AckWait / 3

// averageWriter stores calculated averages under the readings they belong to.
type averageWriter struct {
	api     model.EventManagementApi
	group   func(tenant string) (int, error) // the tenant's group of the resolved stream
	reached func(ctx context.Context, group int) (resolvedPosition, error)
	missing prometheus.Counter
	hold    *storehold.Holder
	unknown bool // the last position could not be read, and that was logged
}

// resolvedPosition is where one group of the resolved stream stands.
type resolvedPosition struct {
	passed uint64 // ordinary persistence has settled everything up to here
	last   uint64 // the newest message
}

// positions are the ones read for one batch. Each is read once, however many averages wait on it.
// Nil is one that could not be read.
type positions map[int]*resolvedPosition

// pendingAverage is one readable average.
type pendingAverage struct {
	msg     messaging.Message
	tenant  string
	event   *resolvedevent.ResolvedEvent
	payload *resolvedevent.ResolvedMeasurementsPayload
}

// readAverage reads msg, or answers false for one that no delivery can make storable.
func readAverage(msg messaging.Message) (pendingAverage, bool) {
	_, tenant, ok := messaging.TenantContextFromSubject(context.Background(), msg.Subject)
	ev, err := resolvedevent.UnmarshalResolvedEvent(msg.Value)
	if !ok || err != nil || ev == nil || ev.AverageOf == nil || ev.AverageOf.StreamSeq == 0 ||
		len(ev.AverageOf.EventId) != model.EventIdSize || ev.EventType != eventtype.Measurement || len(ev.Averages) != 0 {
		return pendingAverage{}, false
	}
	payload, ok := ev.Payload.(*resolvedevent.ResolvedMeasurementsPayload)
	if !ok || payload == nil {
		return pendingAverage{}, false
	}
	for _, sample := range payload.Entries {
		for _, entry := range sample.Entries {
			if !entry.Derived {
				return pendingAverage{}, false
			}
		}
	}
	return pendingAverage{msg: msg, tenant: tenant, event: ev, payload: payload}, true
}

// handle stores a batch and returns the messages to hold. A reading that is still on its way and a
// database that is down are not the message's fault, so neither uses up its deliveries.
func (w *averageWriter) handle(ctx context.Context, msgs []messaging.Message) []messaging.Message {
	batch := make([]pendingAverage, 0, len(msgs))
	for _, msg := range msgs {
		if avg, ok := readAverage(msg); ok {
			batch = append(batch, avg)
			continue
		}
		log.Warn().Msg("Discarding invalid calculated average")
		_ = msg.Ack()
	}
	return w.settle(ctx, batch, positions{})
}

func (w *averageWriter) settle(ctx context.Context, batch []pendingAverage, at positions) (held []messaging.Message) {
	if len(batch) == 0 {
		return nil
	}
	parentless, err := w.store(ctx, batch)
	switch {
	case err == nil:
		return w.awaitParents(ctx, parentless, at)
	case ctx.Err() != nil:
		return nil // shutdown leaves them to the next pod
	case w.hold.Outage(ctx, err):
		log.Warn().Err(err).Int("averages", len(batch)).Msg("Database cannot take averages; holding them")
		for _, avg := range batch {
			held = append(held, avg.msg)
		}
		return held
	case len(batch) > 1:
		// One average, or one erased tenant, is to blame: find it by storing each alone.
		for i := range batch {
			held = append(held, w.settle(ctx, batch[i:i+1], at)...)
		}
		return held
	}
	msg := batch[0].msg
	switch messaging.Dispose(msg, err) {
	case messaging.Retry:
		log.Warn().Err(err).Msg("Cannot store an average; the broker delivers it again")
		msg.Release()
		return nil
	case messaging.Exhausted:
		log.Error().Err(err).Uint64("resolved_seq", batch[0].event.AverageOf.StreamSeq).Msg("Average delivery budget exhausted")
	}
	_ = msg.Ack()
	return nil
}

// store writes a batch in one transaction, acknowledges what it stored once that commits, and returns
// the averages whose reading is not stored.
func (w *averageWriter) store(ctx context.Context, batch []pendingAverage) (parentless []pendingAverage, err error) {
	ctx, cancel := context.WithTimeout(ctx, averageAttempt)
	defer cancel()
	tenants := map[string][]pendingAverage{}
	for _, avg := range batch {
		tenants[avg.tenant] = append(tenants[avg.tenant], avg)
	}
	var stored []pendingAverage
	err = w.api.PersistInTx(ctx, func(tx *gorm.DB) error {
		// In a fixed order, so two replicas take the tenants' fence locks alike.
		for _, tenant := range slices.Sorted(maps.Keys(tenants)) {
			with, without, err := storeAverages(core.WithTenant(ctx, tenant), tx, tenant, tenants[tenant])
			if err != nil {
				return err
			}
			stored, parentless = append(stored, with...), append(parentless, without...)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	for _, avg := range stored {
		_ = avg.msg.Ack()
	}
	return parentless, nil
}

// parentKey is a stored reading as an average names it.
type parentKey struct {
	id, device string
	micros     int64
}

// storeAverages stores one tenant's averages whose reading is there. The lookup includes the
// envelope instant for hypertable pruning. It never recreates a reading, nor follows an alternate ID
// that another reading won.
func storeAverages(ctx context.Context, tx *gorm.DB, tenant string, batch []pendingAverage) (stored, parentless []pendingAverage, err error) {
	tx = tx.WithContext(ctx)
	if err := rdb.ReadFenceIfEnforced(ctx, tx, tenant); err != nil {
		return nil, nil, err
	}
	ids, times := make([][]byte, len(batch)), make([]time.Time, len(batch))
	for i, avg := range batch {
		ids[i], times[i] = avg.event.AverageOf.EventId, avg.event.OccurredTime
	}
	var found []model.Event
	if err := tx.Where("occurred_time IN ? AND event_id IN ? AND event_type = ?", times, ids, eventtype.Measurement).
		Find(&found).Error; err != nil {
		return nil, nil, err
	}
	parents := make(map[parentKey]model.Event, len(found))
	for _, ev := range found {
		parents[parentKey{string(ev.EventId), ev.DeviceToken, ev.OccurredTime.UnixMicro()}] = ev
	}
	var requests []*model.MeasurementEventCreateRequest
	for _, avg := range batch {
		parent, ok := parents[parentKey{string(avg.event.AverageOf.EventId), avg.event.SourceDeviceToken, avg.event.OccurredTime.UnixMicro()}]
		if !ok {
			parentless = append(parentless, avg)
			continue
		}
		of, err := measurementRequests(parent, *avg.payload)
		if err != nil {
			return nil, nil, err
		}
		requests, stored = append(requests, of...), append(stored, avg)
	}
	_, rows, err := model.BuildMeasurementRows(requests)
	if err != nil {
		return nil, nil, err
	}
	if len(rows) > 0 {
		_, err = model.InsertDerivedMeasurementRows(tx, rows)
	}
	return stored, parentless, err
}

// awaitParents returns the averages whose reading ordinary persistence has not passed yet, and settles
// those whose reading it passed without storing it. A reading numbered past the end of the stream was
// in an earlier life of it: nothing will ever pass it.
func (w *averageWriter) awaitParents(ctx context.Context, batch []pendingAverage, at positions) (held []messaging.Message) {
	var late []pendingAverage
	for _, avg := range batch {
		pos := w.position(ctx, avg.tenant, at)
		if seq := avg.event.AverageOf.StreamSeq; pos != nil && (seq <= pos.passed || seq > pos.last) {
			late = append(late, avg)
		} else {
			held = append(held, avg.msg)
		}
	}
	if len(late) == 0 {
		return held
	}
	// The reading could have committed between the lookup and the position.
	absent, err := w.store(ctx, late)
	if err != nil {
		absent = nil
		for _, avg := range late {
			held = append(held, avg.msg) // the next round finds out why
		}
	}
	for _, avg := range absent {
		w.missing.Inc()
		log.Warn().Uint64("resolved_seq", avg.event.AverageOf.StreamSeq).Msg("Average parent absent after persistence passed it")
		_ = avg.msg.Ack()
	}
	return held
}

// position reads where the tenant's group stands, once for all the averages of a batch. Only a
// committed acknowledgement, not delivery to a peer's buffer, proves that a reading was settled. A
// broker that cannot answer says nothing about any reading, so they wait.
func (w *averageWriter) position(ctx context.Context, tenant string, at positions) *resolvedPosition {
	group, err := w.group(tenant)
	if err != nil {
		return nil
	}
	if pos, read := at[group]; read {
		return pos
	}
	at[group] = nil
	pos, err := w.reached(ctx, group)
	if err == nil {
		at[group] = &pos
	}
	if err != nil && !w.unknown && ctx.Err() == nil {
		log.Warn().Err(err).Msg("Cannot read the persistence position; averages wait")
	}
	w.unknown = err != nil
	return at[group]
}

// RunAverages stores the calculated averages until ctx ends. It has no dependency back into ordinary
// persistence.
func RunAverages(ctx context.Context, nmgr *messaging.NatsManager, api model.EventManagementApi,
	hold *storehold.Holder, missing prometheus.Counter) {
	w := averageWriter{api: api, hold: hold, missing: missing, reached: resolvedPositions(nmgr, nmgr.Conn),
		group: func(tenant string) (int, error) { return nmgr.TenantShardGroup(tenant, streams.ResolvedEvents) }}
	nmgr.RunOptionalConsumer(ctx, streams.CalculatedAverages, func(msgs []messaging.Message) []messaging.Message {
		return w.handle(ctx, msgs)
	})
}

// resolvedPositions reads the resolved stream group that an average's reading is numbered in, not the
// averages stream or the position delivered to this replica.
func resolvedPositions(nmgr *messaging.NatsManager, conn func() *nats.Conn) func(context.Context, int) (resolvedPosition, error) {
	ms := nmgr.Microservice
	return func(ctx context.Context, group int) (pos resolvedPosition, err error) {
		ctx, cancel := context.WithTimeout(ctx, fenceLifecycleTimeout)
		defer cancel()
		js, err := conn().JetStream()
		if err != nil {
			return pos, err
		}
		suffix := messaging.GroupSuffix(streams.ResolvedEvents, group)
		stream := messaging.StreamName(ms.InstanceId, suffix)
		consumer, err := js.ConsumerInfo(stream, messaging.ReaderDurableName(ms.InstanceId, ms.FunctionalArea, suffix), nats.Context(ctx))
		if err != nil {
			return pos, err
		}
		info, err := js.StreamInfo(stream, nats.Context(ctx))
		if err != nil {
			return pos, err
		}
		return resolvedPosition{passed: consumer.AckFloor.Stream, last: info.State.LastSeq}, nil
	}
}
