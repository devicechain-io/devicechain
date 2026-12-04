// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"fmt"
	"testing"

	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

// 🔴 The provisioner raises a queue's caps to the configured ones and never lowers them: every
// record held is an uplink a device holds a success PUBACK for.
func TestEnsureMQTT5QueuesRaisesCapsAndNeverShrinksThem(t *testing.T) {
	_, js := queueBroker(t)
	small := MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 10, Replicas: 1}
	require.NoError(t, EnsureMQTT5Queues(t.Context(), js, queueInstance, small))
	target, _ := MQTT5QueueFor(queueInstance, DeviceEventsSubject(queueInstance, "acme", "sensor-1"), false)
	for k := range 5 {
		appendQueue(t, js, target, fmt.Sprintf("r%d", k))
	}

	grown := MQTT5QueueLimits{MaxBytes: 2 << 20, MaxMsgs: 20, Replicas: 1}
	require.NoError(t, EnsureMQTT5Queues(t.Context(), js, queueInstance, grown))
	info, err := js.StreamInfo(target.Stream)
	require.NoError(t, err)
	require.EqualValues(t, 2<<20, info.Config.MaxBytes)
	require.EqualValues(t, 20, info.Config.MaxMsgs)
	require.EqualValues(t, 5, info.State.Msgs)

	shrunk := MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 3, Replicas: 1}
	require.NoError(t, EnsureMQTT5Queues(t.Context(), js, queueInstance, shrunk))
	info, err = js.StreamInfo(target.Stream)
	require.NoError(t, err)
	require.EqualValues(t, 20, info.Config.MaxMsgs, "a lower configured cap leaves the queue as it is")
	require.EqualValues(t, 2<<20, info.Config.MaxBytes)
	require.EqualValues(t, 5, info.State.Msgs, "every acknowledged record is still held")
	got := readerFetch(t, js, MQTT5LaneEvents, 5)
	require.Len(t, got, 5)
	require.Equal(t, "r0", string(got[0].Data), "the oldest record was not evicted")
}

// What an in-place shrink does on the pinned broker, recorded so a broker upgrade that changes it
// is noticed: the held records stay, the queue is over its new cap, and it refuses every new
// record until a reader drains it. Neither outcome is one the provisioner may cause.
func TestLoweringAWorkQueueCapInPlaceLeavesItRefusingAppends(t *testing.T) {
	_, js := queueBroker(t)
	require.NoError(t, EnsureMQTT5Queues(t.Context(), js, queueInstance, testQueueLimits))
	target, _ := MQTT5QueueFor(queueInstance, DeviceEventsSubject(queueInstance, "acme", "sensor-1"), false)
	for k := range 5 {
		appendQueue(t, js, target, fmt.Sprintf("r%d", k))
	}
	info, err := js.StreamInfo(target.Stream)
	require.NoError(t, err)
	cfg := info.Config
	cfg.MaxMsgs = 3
	_, err = js.UpdateStream(&cfg)
	require.NoError(t, err)
	info, err = js.StreamInfo(target.Stream)
	require.NoError(t, err)
	require.EqualValues(t, 5, info.State.Msgs, "the pinned broker keeps records above a lowered cap")
	_, err = js.PublishMsg(&nats.Msg{Subject: target.Subject, Data: []byte("refused")}, nats.ExpectStream(target.Stream))
	require.Error(t, err, "a queue shrunk below its contents refuses new records")
}

// Drain mode never creates a queue, and adopts an existing one with its reader so its retained
// records can still be handed off after the listener is turned off.
func TestAdoptMQTT5QueueDrainsWithoutProvisioning(t *testing.T) {
	_, js := queueBroker(t)
	found, err := AdoptMQTT5Queue(t.Context(), js, queueInstance, MQTT5LaneEvents)
	require.NoError(t, err)
	require.False(t, found)
	_, err = js.StreamInfo(MQTT5QueueStream(queueInstance, MQTT5LaneEvents))
	require.ErrorIs(t, err, nats.ErrStreamNotFound, "drain mode must not create a queue")

	require.NoError(t, EnsureMQTT5Queues(t.Context(), js, queueInstance, testQueueLimits))
	target, _ := MQTT5QueueFor(queueInstance, DeviceEventsSubject(queueInstance, "acme", "sensor-1"), false)
	appendQueue(t, js, target, "held")
	require.NoError(t, js.DeleteConsumer(target.Stream, MQTT5QueueDurable(queueInstance, MQTT5LaneEvents)))
	found, err = AdoptMQTT5Queue(t.Context(), js, queueInstance, MQTT5LaneEvents)
	require.NoError(t, err)
	require.True(t, found)
	got := readerFetch(t, js, MQTT5LaneEvents, 1)
	require.Len(t, got, 1)
	require.Equal(t, "held", string(got[0].Data))

	// A drifted queue is not adopted, as it is not provisioned over.
	require.NoError(t, js.DeleteStream(target.Stream))
	cfg := MQTT5QueueConfig(queueInstance, MQTT5LaneEvents, testQueueLimits)
	cfg.Retention = nats.InterestPolicy
	_, err = js.AddStream(cfg)
	require.NoError(t, err)
	found, err = AdoptMQTT5Queue(t.Context(), js, queueInstance, MQTT5LaneEvents)
	require.True(t, found)
	require.ErrorIs(t, err, errMQTT5Queue)
}
