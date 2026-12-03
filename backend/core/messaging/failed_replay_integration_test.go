// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package messaging

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/streams"
	nats "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

func TestIntegrationReplayFenceRequiresAFullBrokerLifetime(t *testing.T) {
	manager, cleanup := newTestManager(t)
	t.Cleanup(cleanup)
	bucket := LockBucketName(manager.Microservice.InstanceId)
	_, err := manager.js.CreateKeyValue(&nats.KeyValueConfig{Bucket: bucket, TTL: 5 * time.Second})
	require.NoError(t, err)
	_, err = manager.NewReplayDeviceFence()
	require.ErrorContains(t, err, "replay lifecycle lock")
}

func TestIntegrationReplayDeliveryChangesGenerationAfterStreamRecreation(t *testing.T) {
	manager, cleanup := newTestManager(t)
	t.Cleanup(cleanup)
	reader, stream, _ := readerFor(t, manager, streams.InboundEvents)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	subject := ScopedSubject(manager.Microservice.InstanceId, "tenant1", streams.InboundEvents)
	read := func(data string) Message {
		t.Helper()
		_, err := manager.js.Publish(subject, []byte(data), nats.Context(ctx))
		require.NoError(t, err)
		msg, err := reader.ReadMessage(ctx)
		require.NoError(t, err)
		require.Equal(t, data, string(msg.Value))
		require.NoError(t, msg.Ack())
		return msg
	}
	old := read("first")
	info, err := manager.js.StreamInfo(stream)
	require.NoError(t, err)
	require.NoError(t, manager.js.DeleteStream(stream))
	recreated, err := manager.js.AddStream(&info.Config)
	require.NoError(t, err)
	require.NotEqual(t, info.Created, recreated.Created)
	next := read("after recreation")
	require.Equal(t, old.StreamSeq, next.StreamSeq)
	first := ReplaySource(old, streams.InboundEvents)
	second := ReplaySource(next, streams.InboundEvents)
	require.NotEmpty(t, first)
	require.NotEmpty(t, second)
	require.NotEqual(t, first, second)
}

func TestIntegrationRecoveryMetadataOutageKeepsFirstDelivery(t *testing.T) {
	manager, cleanup := newTestManager(t)
	t.Cleanup(cleanup)
	reader, stream, _ := readerFor(t, manager, streams.InboundEvents)
	outage := &recoveryMetadataOutage{JetStreamContext: manager.js, stream: stream}
	outage.failures.Store(2)
	manager.js = outage

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	subject := ScopedSubject(manager.Microservice.InstanceId, "tenant1", streams.InboundEvents)
	_, err := manager.js.Publish(subject, []byte("retained"), nats.Context(ctx))
	require.NoError(t, err)
	message, err := reader.ReadMessage(ctx)
	require.NoError(t, err)
	require.NotEmpty(t, ReplaySource(message, streams.InboundEvents))
	require.EqualValues(t, 1, message.NumDelivered)
	require.Zero(t, outage.failures.Load())
	require.NoError(t, message.Ack())
}

type recoveryMetadataOutage struct {
	nats.JetStreamContext
	stream   string
	failures atomic.Int32
}

func (o *recoveryMetadataOutage) StreamInfo(name string, opts ...nats.JSOpt) (*nats.StreamInfo, error) {
	if name == o.stream && o.failures.Load() > 0 && o.failures.Add(-1) >= 0 {
		return nil, context.DeadlineExceeded
	}
	return o.JetStreamContext.StreamInfo(name, opts...)
}
