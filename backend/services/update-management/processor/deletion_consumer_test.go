// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/deadletter"
	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/devicechain-io/dc-microservice/entityevent"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/devicechain-io/dc-update-management/model"
	"github.com/nats-io/nats.go"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
)

type deletionCall struct {
	tenant, token string
	incarnation   uint64
	deleted       time.Time
}
type fakeDeletionApi struct {
	calls, receipts []deletionCall
	err             error
}

func (f *fakeDeletionApi) DeviceDeleted(ctx context.Context, token string, incarnation uint64, deleted time.Time) error {
	tenant, _ := core.TenantFromContext(ctx)
	f.calls = append(f.calls, deletionCall{tenant, token, incarnation, deleted})
	return f.err
}

func (f *fakeDeletionApi) RecordDeviceDeletion(ctx context.Context, token string, incarnation uint64, deleted time.Time) error {
	tenant, _ := core.TenantFromContext(ctx)
	f.receipts = append(f.receipts, deletionCall{tenant, token, incarnation, deleted})
	return f.err
}

func TestDeletionConsumerUsesSubjectTenantAndDeviceIdentity(t *testing.T) {
	api := &fakeDeletionApi{}
	ms := &core.Microservice{InstanceId: "inst", FunctionalArea: "update-management"}
	c := NewDeletionConsumer(ms, nil, core.NewNoOpLifecycleCallbacks(), api, nil)
	deleted := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	payload, err := entityevent.MarshalEntityDeletedEvent(&entityevent.EntityDeletedEvent{
		EntityType: entity.TypeDevice, EntityId: 17, EntityToken: "dev-1", DeletedTime: deleted,
	})
	require.NoError(t, err)
	d := messaging.MaxDelivery{Original: &nats.RawStreamMsg{Subject: "inst.acme.entity-deleted", Data: payload}}
	require.NoError(t, c.RecoverDeletion(t.Context(), d))
	require.Equal(t, []deletionCall{{"acme", "dev-1", 17, deleted}}, api.receipts)
	require.Empty(t, api.calls, "the recorder must not run inline cleanup")
	ack := &ackRecorder{}
	c.handle(context.Background(), messaging.NewConsumedMessage("inst.acme.entity-deleted", payload, 1, nil, ack))
	require.Equal(t, 1, ack.acks)
	require.Equal(t, []deletionCall{{"acme", "dev-1", 17, deleted}}, api.calls)
	api.err = errors.New("store unavailable")
	ack = &ackRecorder{}
	c.handle(context.Background(), messaging.NewConsumedMessage("inst.acme.entity-deleted", payload, 1, nil, ack))
	require.Zero(t, ack.acks, "a failed write is retried")
	require.Len(t, api.calls, 2)
}

func TestDeletionConsumerAcksNonDevicesAndPoisonWithoutCallingTheApi(t *testing.T) {
	api := &fakeDeletionApi{}
	c := NewDeletionConsumer(&core.Microservice{InstanceId: "inst", FunctionalArea: "update-management"}, nil, core.NewNoOpLifecycleCallbacks(), api, nil)
	for _, ev := range []entityevent.EntityDeletedEvent{
		{EntityType: entity.TypeCustomer, EntityToken: "customer", EntityId: 17, DeletedTime: time.Now()},
		{EntityType: entity.TypeDevice, EntityToken: "", DeletedTime: time.Now()},
		{EntityType: entity.TypeDevice, EntityToken: "dev-1"},
	} {
		payload, err := entityevent.MarshalEntityDeletedEvent(&ev)
		require.NoError(t, err)
		ack := &ackRecorder{}
		c.handle(context.Background(), messaging.NewConsumedMessage("inst.acme.entity-deleted", payload, 1, nil, ack))
		require.Equal(t, 1, ack.acks)
	}
	ack := &ackRecorder{}
	c.handle(context.Background(), messaging.NewConsumedMessage("inst.acme.entity-deleted", []byte("not-proto\xff"), 1, nil, ack))
	require.Equal(t, 1, ack.acks)
	require.Empty(t, api.calls)
}

func TestDeletionConsumerUsesTheSharedFailureDisposition(t *testing.T) {
	for _, tc := range []struct {
		name          string
		err           error
		noSink        bool
		acks, letters int
	}{
		{"cleanup exhausted", &model.DeletionCleanupError{Err: errors.New("write failed")}, false, 1, 1},
		{"receipt exhausted", errors.New("receipt write failed"), false, 0, 1},
		{"no sink", &model.DeletionCleanupError{Err: errors.New("write failed")}, true, 1, 0},
		{"erased", rdb.ErrTenantPurged, false, 1, 0},
		{"hold released", messaging.ErrHoldReleased, false, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := &fakeDeletionApi{err: tc.err}
			dead := &letterRecorder{}
			ms := &core.Microservice{InstanceId: "inst", FunctionalArea: "update-management"}
			var sink *deadletter.Sink
			if !tc.noSink {
				sink = deadletter.NewProducer(ms).NewSink(dead)
			}
			rc := NewDeletionConsumer(ms, nil, core.NewNoOpLifecycleCallbacks(), api, sink)
			payload, err := entityevent.MarshalEntityDeletedEvent(&entityevent.EntityDeletedEvent{
				EntityType: entity.TypeDevice, EntityToken: "valve-7", DeletedTime: time.Now().UTC(),
			})
			require.NoError(t, err)
			// Unknown protobuf fields put the fact over the cap without changing the token.
			payload = append(payload, bytes.Repeat([]byte{0x28, 1}, 2100)...)
			ack := &ackRecorder{}
			msg := messaging.NewConsumedMessage("inst.acme.entity-deleted", payload, messaging.MaxDeliver, nil, ack).
				WithOrigin(messaging.Origin{Suffix: streams.EntityDeleted, Stream: "inst_entity-deleted", Consumer: "inst_update-management_entity-deleted", Seq: 5})
			var logs bytes.Buffer
			rc.handle(zerolog.New(&logs).WithContext(t.Context()), msg)
			require.Len(t, api.calls, 1)
			require.Equal(t, tc.acks, ack.acks)
			require.Len(t, dead.msgs, tc.letters)
			if tc.noSink {
				require.Contains(t, logs.String(), "without a dead-letter sink")
			}
			if tc.letters > 0 {
				letter, err := deadletter.Unmarshal(dead.msgs[0].Value)
				require.NoError(t, err)
				require.Equal(t, deadletter.ReasonExhausted, letter.Reason)
				require.Equal(t, "valve-7", letter.Reference)
				require.Equal(t, tc.err.Error(), letter.Detail)
				require.Equal(t, "an entity-deleted fact could not be applied after every delivery attempt", letter.Summary)
				require.Equal(t, payload[:4096], []byte(letter.Payload))
			}
		})
	}
}
