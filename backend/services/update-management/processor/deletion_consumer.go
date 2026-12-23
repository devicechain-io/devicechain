// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/deadletter"
	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/devicechain-io/dc-microservice/entityevent"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/storehold"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/devicechain-io/dc-update-management/model"
	"github.com/rs/zerolog/log"
)

// DeletionApi is the slice of the API the deletion consumer uses.
type DeletionApi interface {
	DeviceDeleted(ctx context.Context, deviceToken string, incarnation uint64, deletedTime time.Time) error
	RecordDeviceDeletion(ctx context.Context, deviceToken string, incarnation uint64, deletedTime time.Time) error
}

// DeletionConsumer voids assignments covered by device-management's retained deletion
// facts. Transient failures use the same hold, retry and dead-letter discipline as reports.
type DeletionConsumer struct {
	Microservice *core.Microservice
	Reader       messaging.MessageReader
	Api          DeletionApi

	dead *deadletter.Sink

	// Hold keeps a deletion outside its delivery budget while the store is unavailable.
	Hold *storehold.Holder

	procCtx    context.Context
	procCancel context.CancelFunc
	readerWG   sync.WaitGroup
	readPacer  *core.ReadPacer

	lifecycle core.LifecycleManager
}

// NewDeletionConsumer creates the consumer over its dedicated reader.
func NewDeletionConsumer(ms *core.Microservice, reader messaging.MessageReader, callbacks core.LifecycleCallbacks,
	api DeletionApi, dead *deadletter.Sink) *DeletionConsumer {
	rc := &DeletionConsumer{Microservice: ms, Reader: reader, Api: api, dead: dead}
	name := fmt.Sprintf("%s-%s", ms.FunctionalArea, "entity-deleted-proc")
	rc.lifecycle = core.NewLifecycleManager(name, rc, callbacks)
	return rc
}

func (rc *DeletionConsumer) pacer() *core.ReadPacer {
	if rc.readPacer == nil {
		rc.readPacer = core.NewReadPacer(rc.Microservice, "entity-deleted")
	}
	return rc.readPacer
}

// Initialize component.
func (rc *DeletionConsumer) Initialize(ctx context.Context) error {
	return rc.lifecycle.Initialize(ctx)
}

// ExecuteInitialize builds the cancelable read context.
func (rc *DeletionConsumer) ExecuteInitialize(ctx context.Context) error {
	rc.procCtx, rc.procCancel = context.WithCancel(ctx)
	return nil
}

// Start component.
func (rc *DeletionConsumer) Start(ctx context.Context) error { return rc.lifecycle.Start(ctx) }

// ExecuteStart launches the read loop.
func (rc *DeletionConsumer) ExecuteStart(ctx context.Context) error {
	rc.readerWG.Add(1)
	go func() {
		defer rc.readerWG.Done()
		messaging.RunConsumer(rc.procCtx, rc.Reader, rc.pacer(), func(msg messaging.Message) bool {
			rc.handle(rc.procCtx, msg)
			return true
		})
	}()
	return nil
}

// handle applies one deletion fact and acks it or leaves it unacked for redelivery.
func (rc *DeletionConsumer) handle(ctx context.Context, msg messaging.Message) {
	msgctx, ev, err := entityevent.DecodeDeletion(ctx, msg)
	if err != nil || !applicableDeletion(ev) {
		log.Warn().Err(err).Str("subject", msg.Subject).Msg("Entity-deleted fact dropped: it does not decode to a device.")
		msg.Ack()
		return
	}
	ctx2 := rc.procCtx
	if ctx2 == nil {
		ctx2 = ctx
	}
	if err := rc.Hold.RunCtx(ctx2, msgctx, []messaging.Message{msg}, func(c context.Context) error {
		return rc.Api.DeviceDeleted(c, ev.EntityToken, uint64(ev.EntityId), ev.DeletedTime)
	}); err != nil {
		rc.retryOrDrop(msgctx, msg, ev.EntityToken, err)
		return
	}
	msg.Ack()
}

func applicableDeletion(ev *entityevent.EntityDeletedEvent) bool {
	return ev.EntityType == entity.TypeDevice && ev.EntityToken != "" && !ev.DeletedTime.IsZero()
}

// RecoverDeletion records the fact from the max-delivery recorder. The sweep owns cleanup.
func (rc *DeletionConsumer) RecoverDeletion(ctx context.Context, d messaging.MaxDelivery) error {
	if d.Original == nil {
		return nil
	}
	msg := messaging.Message{Subject: d.Original.Subject, Value: d.Original.Data}
	ctx, ev, err := entityevent.DecodeDeletion(ctx, msg)
	tenant, _ := core.TenantFromContext(ctx)
	if err != nil || !applicableDeletion(ev) || msg.Subject != messaging.ScopedSubject(rc.Microservice.InstanceId, tenant, streams.EntityDeleted) {
		return nil
	}
	err = rc.Api.RecordDeviceDeletion(ctx, ev.EntityToken, uint64(ev.EntityId), ev.DeletedTime)
	if errors.Is(err, rdb.ErrTenantPurged) {
		return nil
	}
	return err
}

func (rc *DeletionConsumer) retryOrDrop(ctx context.Context, msg messaging.Message, token string, err error) {
	var cleanup *model.DeletionCleanupError
	if rc.dead != nil {
		ctx = log.With().Str("device", token).Logger().WithContext(ctx)
	}
	d := entityevent.SettleDeletion(ctx, msg, err, entityevent.ExhaustionPolicy{
		Sink: rc.dead,
		Letter: deadletter.Exhausted{
			Summary:      "an entity-deleted fact could not be applied after every delivery attempt",
			Reference:    token,
			MaxPayload:   maxDeadLetterPayload,
			LeaveUnacked: !errors.As(err, &cleanup),
		},
		NoLetterReason: "Entity-deleted fact failed past the redelivery cap without a dead-letter sink.",
	})
	switch d {
	case messaging.Retry:
		log.Warn().Err(err).Str("device", token).Msg("Entity-deleted fact failed; will retry on redelivery.")
	case messaging.Exhausted:
		if rc.dead != nil {
			log.Error().Err(err).Str("device", token).Int("attempts", msg.NumDelivered).
				Msg("Entity-deleted fact failed past the redelivery cap; dead-lettering.")
		}
	}
}

// Stop component.
func (rc *DeletionConsumer) Stop(ctx context.Context) error { return rc.lifecycle.Stop(ctx) }

// ExecuteStop cancels the read loop and waits for it to exit before the reader is torn down.
func (rc *DeletionConsumer) ExecuteStop(context.Context) error {
	if rc.procCancel != nil {
		rc.procCancel()
	}
	rc.readerWG.Wait()
	return nil
}

// Terminate component.
func (rc *DeletionConsumer) Terminate(ctx context.Context) error { return rc.lifecycle.Terminate(ctx) }

// ExecuteTerminate is a no-op; the reader is owned by the NATS manager.
func (rc *DeletionConsumer) ExecuteTerminate(context.Context) error { return nil }
