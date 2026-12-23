// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"testing"

	"github.com/devicechain-io/dc-device-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/devicechain-io/dc-microservice/entityevent"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nats.go/jetstream"
	"github.com/stretchr/testify/require"
)

type deletionMessageWriter struct {
	messaging.MessageWriter
	messages []messaging.Message
	err      error
}

func (w *deletionMessageWriter) WriteMessages(_ context.Context, messages ...messaging.Message) error {
	w.messages = append(w.messages, messages...)
	return w.err
}

// Pins unstable or cross-tenant deduplication IDs that would duplicate or suppress facts.
func TestEntityDeletedDedupID(t *testing.T) {
	require.Equal(t, "entdel/acme/device/42", EntityDeletedDedupID("acme", entity.TypeDevice, 42))
	require.NotEqual(t, EntityDeletedDedupID("acme", entity.TypeDevice, 42), EntityDeletedDedupID("other", entity.TypeDevice, 42))
	require.NotEqual(t, EntityDeletedDedupID("acme", entity.TypeDevice, 42), EntityDeletedDedupID("acme", entity.TypeAsset, 42))
	require.NotEqual(t, EntityDeletedDedupID("acme", entity.TypeDevice, 42), EntityDeletedDedupID("acme", entity.TypeDevice, 43))
}

// Pins swallowed broker errors, missing deduplication, and publishing without a tenant.
func TestTheEntityDeletionWriterAcknowledgesOnlyTenantScopedPublishes(t *testing.T) {
	broker := &deletionMessageWriter{err: nats.ErrTimeout}
	w := NewEntityDeletedWriter(broker, func() bool { return false })
	event := &entityevent.EntityDeletedEvent{EntityType: entity.TypeDevice, EntityId: 42, EntityToken: "device"}
	ctx := core.WithTenant(context.Background(), "acme")
	err := w.PublishEntityDeleted(ctx, event)
	require.ErrorIs(t, err, broker.err)
	require.ErrorIs(t, err, model.ErrOutboxBrokerUnavailable)
	require.Len(t, broker.messages, 1)
	require.Equal(t, "entdel/acme/device/42", broker.messages[0].DedupID)
	require.Error(t, w.PublishEntityDeleted(context.Background(), event))
	require.Len(t, broker.messages, 1)
	broker.err = nil
	require.NoError(t, w.PublishEntityDeleted(ctx, event))
	require.Len(t, broker.messages, 2)
	require.Equal(t, broker.messages[0].DedupID, broker.messages[1].DedupID)
}

// A live connection whose stream does not answer is a shared outage: the pass must stop after one
// attempt rather than make every tenant wait out the same timeout. A refusal of the one message
// stays local to its tenant.
func TestAnUnansweredStreamOnALiveConnectionIsASharedOutage(t *testing.T) {
	up := func() bool { return true }
	for name, err := range map[string]error{
		"timeout":            nats.ErrTimeout,
		"no responders":      nats.ErrNoResponders,
		"no stream response": jetstream.ErrNoStreamResponse,
		"deadline":           context.DeadlineExceeded,
	} {
		require.ErrorIs(t, classifyOutboxPublishError(err, up), model.ErrOutboxBrokerUnavailable, name)
	}
	refusal := errors.New("nats: maximum payload exceeded")
	require.NotErrorIs(t, classifyOutboxPublishError(refusal, up), model.ErrOutboxBrokerUnavailable)
}
