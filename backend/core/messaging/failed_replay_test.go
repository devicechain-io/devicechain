// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"crypto/sha256"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/streams"
	nats "github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

func TestReplayReplyRequiresDedicatedInbox(t *testing.T) {
	prefix := InboxPrefix(config.NatsReplayRequester)
	require.True(t, ReplayReply(prefix+".random.token"))
	for _, reply := range []string{"inst.foreign.resolved-events", prefix, prefix + "suffix.token",
		prefix + ".*", prefix + ".>", prefix + "..token"} {
		require.False(t, ReplayReply(reply), reply)
	}
}

func TestReplayCapabilityBindsStoredArchiveAndVerifiedTenant(t *testing.T) {
	at := time.Now().UTC()
	record := StoredMessage{Sequence: 24, Time: at, Value: []byte("retained-record")}
	ref := ReplayArchiveRef{Sequence: 24, TimeNanos: at.UnixNano(), Digest: sha256.Sum256(record.Value),
		Mode: "resolve", ExpiresNanos: at.Add(time.Second).UnixNano()}
	capability := SignReplayCapability(ref, "tenant-a", "replay-key")
	require.True(t, capability.Valid(record, "tenant-a", "replay-key", at))
	require.False(t, capability.Valid(record, "tenant-b", "replay-key", at))
	require.False(t, capability.Valid(record, "tenant-a", "foreign-key", at))
	require.False(t, capability.Valid(record, "tenant-a", "replay-key", at.Add(2*time.Second)))
	changed := record
	changed.Value = []byte("other-record")
	require.False(t, capability.Valid(changed, "tenant-a", "replay-key", at))
	changed = record
	changed.Sequence++
	require.False(t, capability.Valid(changed, "tenant-a", "replay-key", at))
	changed = record
	changed.Time = changed.Time.Add(time.Nanosecond)
	require.False(t, capability.Valid(changed, "tenant-a", "replay-key", at))
}

func TestRecoverySourceSurvivesAnEnvelopeSplitAndNamesItsGeneration(t *testing.T) {
	gen := time.Unix(100, 0)
	original := Message{StreamSeq: 5, StreamGeneration: gen, member: &memberInfo{index: 7}}
	source := ReplaySource(original, streams.InboundEvents)
	copy := Message{StreamSeq: 15, StreamGeneration: gen.Add(time.Second), Headers: map[string]string{
		HeaderRetry: RetryHeader(5, 7, 2), HeaderReplaySource: source,
	}}
	ApplyRetryHeader(&copy)
	require.Equal(t, source, ReplaySource(copy, streams.InboundEvents))
	require.Empty(t, ReplaySource(copy, streams.IntegrationUplinks))
	delete(copy.Headers, HeaderReplaySource)
	require.Empty(t, ReplaySource(copy, streams.InboundEvents))
	original.StreamGeneration = gen.Add(time.Second)
	require.NotEqual(t, source, ReplaySource(original, streams.InboundEvents))
}

func TestRecoveryMetadataOutageKeepsFirstDelivery(t *testing.T) {
	manager, cleanup := newTestManager(t)
	t.Cleanup(cleanup)
	manager.Microservice.InstanceConfiguration.Infrastructure.Messaging.FailedEventReplay = true
	const ackWait = 600 * time.Millisecond
	manager.SetAckWaitForTesting(t, ackWait)
	reader, stream, durable := readerFor(t, manager, streams.InboundEvents)
	js := manager.js
	subject := ScopedSubject(manager.Microservice.InstanceId, "tenant1", streams.InboundEvents)
	other, err := js.PullSubscribe(reader.subject, durable, nats.Bind(stream, durable))
	require.NoError(t, err)
	t.Cleanup(func() { _ = other.Unsubscribe() })

	outage := &recoveryMetadataOutage{JetStreamContext: js, stream: stream, started: make(chan struct{})}
	manager.js = outage
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err = js.Publish(subject, []byte("retained"), nats.Context(ctx))
	require.NoError(t, err)

	type result struct {
		message Message
		err     error
	}
	got := make(chan result, 1)
	go func() {
		message, err := reader.ReadMessage(ctx)
		got <- result{message, err}
	}()
	select {
	case <-outage.started:
	case <-ctx.Done():
		t.Fatal("the reader did not hit the metadata outage")
	}

	// Wait for a competing pull through more than one AckWait while metadata
	// remains unavailable. The original delivery's metadata alone cannot say
	// whether the broker has handed a second delivery to another reader.
	redeliveries, pullErr := other.Fetch(1, nats.MaxWait(3*ackWait))
	outage.recovered.Store(true)
	require.ErrorIs(t, pullErr, nats.ErrTimeout)
	require.Empty(t, redeliveries)
	first := <-got
	require.NoError(t, first.err)
	require.NotEmpty(t, ReplaySource(first.message, streams.InboundEvents))
	require.EqualValues(t, 1, first.message.NumDelivered)
	require.NoError(t, first.message.Ack())
}

type recoveryMetadataOutage struct {
	nats.JetStreamContext
	stream    string
	started   chan struct{}
	first     sync.Once
	recovered atomic.Bool
}

func (o *recoveryMetadataOutage) StreamInfo(name string, opts ...nats.JSOpt) (*nats.StreamInfo, error) {
	if name == o.stream && !o.recovered.Load() {
		o.first.Do(func() { close(o.started) })
		return nil, context.DeadlineExceeded
	}
	return o.JetStreamContext.StreamInfo(name, opts...)
}

func TestRecoveryBatchSurvivesTemporaryMetadataFailure(t *testing.T) {
	generation := time.Unix(13, 0)
	for _, observed := range []time.Time{generation, generation.Add(time.Second)} {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		calls, progress := 0, 0
		ok := confirmRecoveryGeneration(ctx, generation, func(context.Context) (time.Time, error) {
			calls++
			if calls == 1 {
				return time.Time{}, context.DeadlineExceeded
			}
			return observed, nil
		}, func() { progress++ })
		cancel()
		require.Equal(t, observed == generation, ok)
		require.Equal(t, 2, calls)
		require.Equal(t, 1, progress, "the fetched batch keeps its delivery while metadata recovers")
	}
}

func TestReplayOffDoesNotTrackInboundStreamGeneration(t *testing.T) {
	manager, cleanup := newTestManager(t)
	t.Cleanup(cleanup)
	for _, stream := range []string{streams.InboundEvents, streams.IntegrationUplinks} {
		reader, _, _ := readerFor(t, manager, stream)
		require.False(t, reader.tracksRecoverySource())
	}
}

func TestReplayDeliveryChangesGenerationAfterStreamRecreation(t *testing.T) {
	manager, cleanup := newTestManager(t)
	t.Cleanup(cleanup)
	// Exercise the reader's generation tracking independently of the startup release lock.
	manager.Microservice.InstanceConfiguration.Infrastructure.Messaging.FailedEventReplay = true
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
