// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package entityevent_test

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
	"github.com/devicechain-io/dc-microservice/test/msgtest"
	"github.com/rs/zerolog"
	"github.com/stretchr/testify/require"
)

type deletionAck struct{ calls int }

func (a *deletionAck) Ack() error { a.calls++; return nil }

func TestDecodeDeletion(t *testing.T) {
	ctx := core.WithTenant(t.Context(), "wrong")
	at := time.Date(2026, 11, 18, 10, 0, 0, 123, time.UTC)
	for _, tc := range []struct {
		name string
		want entityevent.EntityDeletedEvent
	}{
		{"broker inspection", entityevent.EntityDeletedEvent{EntityType: entity.TypeAsset, EntityId: 9, EntityToken: "pump-9", DeletedTime: at}},
		{"pre-replay drain", entityevent.EntityDeletedEvent{EntityType: entity.TypeDevice, EntityId: 1, EntityToken: "live", DeletedTime: at}},
		{"unstamped device", entityevent.EntityDeletedEvent{EntityType: entity.TypeDevice, EntityToken: "legacy", DeletedTime: at}},
		{"consumer decides required fields", entityevent.EntityDeletedEvent{EntityType: entity.TypeCustomer}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, err := entityevent.MarshalEntityDeletedEvent(&tc.want)
			require.NoError(t, err)
			ack := &deletionAck{}
			msg := messaging.NewConsumedMessage("inst.acme.entity-deleted", body, 0, nil, ack)
			tctx, got, err := entityevent.DecodeDeletion(ctx, msg)
			require.NoError(t, err)
			tenant, ok := core.TenantFromContext(tctx)
			require.True(t, ok)
			require.Equal(t, "acme", tenant)
			require.Equal(t, &tc.want, got)
			require.Zero(t, ack.calls)
		})
	}

	body, err := entityevent.MarshalEntityDeletedEvent(&entityevent.EntityDeletedEvent{EntityType: entity.TypeDevice, EntityToken: "d", DeletedTime: at})
	require.NoError(t, err)
	for _, msg := range []messaging.Message{
		{Subject: "no-tenant", Value: body},
		{Subject: "inst.acme.entity-deleted", Value: []byte{0xff}},
	} {
		_, got, err := entityevent.DecodeDeletion(ctx, msg)
		require.Error(t, err)
		require.Nil(t, got)
	}
}

func TestSettleDeletionWithoutSink(t *testing.T) {
	boom := errors.New("write failed")
	for _, tc := range []struct {
		delivered int
		cause     error
		want      messaging.Disposition
		acks      int
	}{
		{1, boom, messaging.Retry, 0},
		{messaging.MaxDeliver, boom, messaging.Exhausted, 1},
		{messaging.MaxDeliver, messaging.ErrHoldReleased, messaging.Retry, 0},
		{messaging.MaxDeliver, rdb.ErrTenantPurged, messaging.TenantErased, 1},
	} {
		var logs bytes.Buffer
		ctx := zerolog.New(&logs).WithContext(core.WithTenant(t.Context(), "acme"))
		ack := &deletionAck{}
		msg := messaging.NewConsumedMessage("inst.acme.entity-deleted", nil, tc.delivered, nil, ack)
		policy := entityevent.ExhaustionPolicy{NoLetterReason: "repaired by sweep"}
		require.Equal(t, tc.want, entityevent.SettleDeletion(ctx, msg, tc.cause, policy))
		require.Equal(t, tc.acks, ack.calls)
		if tc.want == messaging.Exhausted {
			require.Contains(t, logs.String(), policy.NoLetterReason)
		} else {
			require.Empty(t, logs.String())
		}
	}
}

func TestSettleDeletionRequiresReasonBeforeAck(t *testing.T) {
	ack := &deletionAck{}
	msg := messaging.NewConsumedMessage("inst.acme.entity-deleted", nil, messaging.MaxDeliver, nil, ack)
	require.Panics(t, func() {
		entityevent.SettleDeletion(t.Context(), msg, errors.New("failed"), entityevent.ExhaustionPolicy{NoLetterReason: " "})
	})
	require.Zero(t, ack.calls)
}

type deletionWriter struct {
	msgtest.MockMessageWriter
	t   *testing.T
	ack *deletionAck
}

func (w *deletionWriter) WriteMessages(ctx context.Context, msgs ...messaging.Message) error {
	require.Zero(w.t, w.ack.calls, "letter must precede the ack")
	return w.MockMessageWriter.WriteMessages(ctx, msgs...)
}

func TestSettleDeletionLettersBeforeAck(t *testing.T) {
	ack := &deletionAck{}
	writer := &deletionWriter{t: t, ack: ack}
	writer.On("WriteMessages").Return(nil).Once()
	producer := deadletter.NewProducer(&core.Microservice{FunctionalArea: "command-delivery"})
	msg := messaging.NewConsumedMessage("inst.acme.entity-deleted", []byte("fact"), messaging.MaxDeliver, nil, ack).
		WithOrigin(messaging.Origin{Suffix: streams.EntityDeleted, Stream: "s", Consumer: "c", Seq: 1})
	policy := entityevent.ExhaustionPolicy{
		Sink:   producer.NewSink(writer),
		Letter: deadletter.Exhausted{Summary: "deletion failed", Reference: "d"},
	}
	d := entityevent.SettleDeletion(core.WithTenant(t.Context(), "acme"), msg, errors.New("failed"), policy)
	require.Equal(t, messaging.Exhausted, d)
	writer.AssertExpectations(t)
	require.Equal(t, 1, ack.calls)
}
