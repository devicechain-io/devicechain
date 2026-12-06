// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"fmt"
	"testing"

	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

// 🔴 The hook raises a queue's caps to the configured ones IN PLACE and never lowers them: every
// record held is an uplink a device holds a success PUBACK for. Growing keeps the stream's
// incarnation; a lower cap waits for the next, drained generation.
func TestMQTT5TopologyGrowsCapsInPlaceAndNeverShrinksThem(t *testing.T) {
	_, js := queueBroker(t)
	provisionQueues(t, js, MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 10, Replicas: 1})
	target := queueTarget(t, DeviceEventsSubject(queueInstance, "acme", "sensor-1"))
	for k := range 5 {
		appendQueue(t, js, target, fmt.Sprintf("r%d", k))
	}
	before, err := js.StreamInfo(target.Stream)
	require.NoError(t, err)

	provisionQueues(t, js, MQTT5QueueLimits{MaxBytes: 2 << 20, MaxMsgs: 20, Replicas: 1})
	info, err := js.StreamInfo(target.Stream)
	require.NoError(t, err)
	require.EqualValues(t, 2<<20, info.Config.MaxBytes)
	require.EqualValues(t, 20, info.Config.MaxMsgs)
	require.EqualValues(t, 5, info.State.Msgs)
	require.True(t, info.Created.Equal(before.Created), "caps grew in place, not by replacing the queue")
	require.Equal(t, before.State.LastSeq, info.State.LastSeq)

	provisionQueues(t, js, MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 3, Replicas: 1})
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
// record until a reader drains it. Neither outcome is one the hook may cause.
func TestLoweringAWorkQueueCapInPlaceLeavesItRefusingAppends(t *testing.T) {
	_, js := queueBroker(t)
	provisionQueues(t, js, testQueueLimits)
	target := queueTarget(t, DeviceEventsSubject(queueInstance, "acme", "sensor-1"))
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
