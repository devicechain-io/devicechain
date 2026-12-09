// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"strconv"
	"testing"

	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

// 🔴 A NEW GENERATION CANNOT BE CREATED BESIDE THE OLD ONE. A generation renames the queues and their
// readers but not the subjects they capture (MQTT5QueuePublishSubjects carries no generation), and
// JetStream refuses a stream whose subjects overlap a live one. So a generation change is a
// transition, not a rolling overlap: while the previous generation's queues exist, reconciling the
// next one fails, names the overlap, and leaves the previous generation, and what it holds, exactly
// as it was. Only once the previous generation is gone does the next one build. Pinned here so the
// lifecycle that changes generations (disable, re-enable) is designed against what the broker does.
func TestMQTT5TopologyANewGenerationCannotOverlapTheLiveOne(t *testing.T) {
	_, js := queueBroker(t)
	_, err := reconcileTopology(t, js)
	require.NoError(t, err)
	appendQueue(t, js, queueTarget(t, DeviceEventsSubject(queueInstance, "acme", "s")), "held")
	before := topologyIdentity(t, js)

	previous, err := strconv.ParseUint(queueGeneration, 10, 64)
	require.NoError(t, err)
	next := strconv.FormatUint(previous+1, 10)
	err = ReconcileMQTT5Topology(t.Context(), js, queueInstance, next, testQueueLimits, func(string, string, string) {})
	require.Error(t, err, "a generation was built while the previous generation's queues still capture its subjects")
	require.ErrorContains(t, err, "overlap")
	for _, lane := range MQTT5Lanes() {
		_, err := js.StreamInfo(MQTT5QueueStream(queueInstance, next, lane))
		require.ErrorIs(t, err, nats.ErrStreamNotFound, "a queue of the refused generation exists")
	}
	require.Equal(t, before, topologyIdentity(t, js), "the refused generation disturbed the live one")

	for _, lane := range MQTT5Lanes() {
		require.NoError(t, js.DeleteStream(MQTT5QueueStream(queueInstance, queueGeneration, lane)))
	}
	require.NoError(t, js.DeleteKeyValue(MQTT5WorkerBucket(queueInstance, queueGeneration)))
	require.NoError(t, ReconcileMQTT5Topology(t.Context(), js, queueInstance, next, testQueueLimits, func(string, string, string) {}),
		"the next generation once the previous one is gone")
}
