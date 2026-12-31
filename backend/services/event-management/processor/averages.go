// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/resolvedevent"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/nats-io/nats.go"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

type averageWriter struct {
	api     model.EventManagementApi
	floor   func(context.Context, string) (uint64, error)
	missing prometheus.Counter
}

var errParentPending = errors.New("resolved event not yet persisted")

func (w *averageWriter) handle(ctx context.Context, msg messaging.Message) {
	defer msg.Release()
	ctx, tenant, ok := messaging.TenantContextFromSubject(ctx, msg.Subject)
	ev, err := resolvedevent.UnmarshalResolvedEvent(msg.Value)
	if !ok || err != nil || ev == nil || ev.AverageOf == nil || ev.AverageOf.StreamSeq == 0 ||
		len(ev.AverageOf.EventId) != model.EventIdSize || ev.EventType != eventtype.Measurement || len(ev.Averages) != 0 {
		log.Warn().Msg("Discarding invalid calculated average")
		_ = msg.Ack()
		return
	}
	payload, ok := ev.Payload.(*resolvedevent.ResolvedMeasurementsPayload)
	if !ok || payload == nil {
		_ = msg.Ack()
		return
	}
	for _, sample := range payload.Entries {
		for _, entry := range sample.Entries {
			if !entry.Derived {
				_ = msg.Ack()
				return
			}
		}
	}

	ctx, cancel := context.WithTimeout(ctx, fenceLifecycleTimeout)
	defer cancel()
	err = w.insert(ctx, tenant, ev, payload)
	if errors.Is(err, errParentPending) {
		// Never hold a transaction across the broker call. Only a committed
		// acknowledgement, not delivery to a peer's buffer, proves settlement.
		var floor uint64
		floor, err = w.floor(ctx, tenant)
		if err == nil && floor < ev.AverageOf.StreamSeq {
			err = errParentPending
		} else if err == nil {
			// The parent could have committed between the lookup and the floor.
			err = w.insert(ctx, tenant, ev, payload)
			if errors.Is(err, errParentPending) {
				w.missing.Inc()
				log.Warn().Uint64("resolved_seq", ev.AverageOf.StreamSeq).Msg("Average parent absent after persistence passed it")
				err = nil
			}
		}
	}
	if err != nil {
		switch messaging.Dispose(msg, err) {
		case messaging.Retry:
			// AckWait paces redelivery without tying up either reader.
			return
		case messaging.Exhausted:
			log.Warn().Uint64("resolved_seq", ev.AverageOf.StreamSeq).Msg("Average delivery budget exhausted")
		}
	}
	_ = msg.Ack()
}

// The parent key includes the envelope instant for hypertable pruning. Never
// recreate a parent or follow an alternate ID that another reading won.
func (w *averageWriter) insert(ctx context.Context, tenant string, ev *resolvedevent.ResolvedEvent,
	payload *resolvedevent.ResolvedMeasurementsPayload) error {
	return w.api.PersistInTx(ctx, func(tx *gorm.DB) error {
		if err := rdb.ReadFenceIfEnforced(ctx, tx, tenant); err != nil {
			return err
		}
		var parent model.Event
		result := tx.WithContext(ctx).Where("occurred_time = ?", ev.OccurredTime).
			Where("event_id = ?", ev.AverageOf.EventId).
			Where("device_token = ? AND event_type = ?", ev.SourceDeviceToken, eventtype.Measurement).
			Limit(1).Find(&parent)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return errParentPending
		}
		requests, err := measurementRequests(parent, *payload)
		if err != nil {
			return err
		}
		_, rows, err := model.BuildMeasurementRows(requests)
		if err != nil {
			return err
		}
		_, err = model.InsertDerivedMeasurementRows(tx.WithContext(ctx), rows)
		return err
	})
}

// RunAverages has no dependency back into ordinary persistence. The optional
// stream is provisioned by broker-admin, never by this reader. Probe until
// enablement, without turning absence into a startup failure or a read error.
func RunAverages(ctx context.Context, nmgr *messaging.NatsManager, api model.EventManagementApi,
	missing prometheus.Counter) {
	if !streams.IsDeclared(streams.CalculatedAverages) {
		return
	}
	js, err := nmgr.Conn().JetStream()
	if err != nil {
		log.Warn().Err(err).Msg("Calculated averages unavailable")
		return
	}
	ms := nmgr.Microservice
	name := messaging.StreamName(ms.InstanceId, streams.CalculatedAverages)
	for ctx.Err() == nil {
		probe, cancel := context.WithTimeout(ctx, fenceLifecycleTimeout)
		_, err = js.StreamInfo(name, nats.Context(probe))
		cancel()
		if err == nil {
			break
		}
		if !errors.Is(err, nats.ErrStreamNotFound) {
			log.Warn().Err(err).Msg("Cannot check for calculated averages")
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Minute):
		}
	}
	if ctx.Err() != nil {
		return
	}
	reader, err := nmgr.NewReader(streams.CalculatedAverages, messaging.ReaderWithCapacity(1))
	if err != nil {
		log.Warn().Err(err).Msg("Cannot open calculated averages")
		return
	}
	w := averageWriter{api: api, missing: missing, floor: resolvedFloor(nmgr, js)}
	// Exhaustion stops only this optional consumer.
	messaging.RunConsumer(ctx, reader, core.NewReadPacer(nil, streams.CalculatedAverages), func(msg messaging.Message) bool {
		w.handle(ctx, msg)
		return true
	})
}

// The parent sequence belongs to the tenant's resolved stream group, not
// the averages stream or the position delivered to this replica.
func resolvedFloor(nmgr *messaging.NatsManager, js nats.JetStreamContext) func(context.Context, string) (uint64, error) {
	ms := nmgr.Microservice
	return func(ctx context.Context, tenant string) (uint64, error) {
		group, err := nmgr.TenantShardGroup(tenant, streams.ResolvedEvents)
		if err != nil {
			return 0, err
		}
		suffix := messaging.GroupSuffix(streams.ResolvedEvents, group)
		info, err := js.ConsumerInfo(messaging.StreamName(ms.InstanceId, suffix),
			messaging.ReaderDurableName(ms.InstanceId, ms.FunctionalArea, suffix), nats.Context(ctx))
		if err != nil {
			return 0, err
		}
		return info.AckFloor.Stream, nil
	}
}
