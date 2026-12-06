// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build unix

package messaging

import (
	"context"
	"fmt"
	"testing"
	"time"

	dctest "github.com/devicechain-io/dc-microservice/test"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func clusterJS(t *testing.T) (*nats.Conn, nats.JetStreamContext) {
	t.Helper()
	servers := dctest.StartJetStreamCluster(t, 3)
	nc, err := nats.Connect(servers[0].ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	js, err := nc.JetStream()
	require.NoError(t, err)
	return nc, js
}

func reconcileEventually(t *testing.T, ctx context.Context, js nats.JetStreamContext, limits MQTT5QueueLimits) {
	t.Helper()
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		check, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		require.NoError(c, ReconcileMQTT5Topology(check, js, queueInstance, queueGeneration, limits, func(string, string, string) {}))
	}, 30*time.Second, 200*time.Millisecond)
}

// An HA rollout raises the replicas of an existing generation in place: the same queue incarnation,
// the same held record, every lane, its reader and the heartbeat bucket at R3.
func TestMQTT5TopologyRaisesExistingReplicasInPlaceOnACluster(t *testing.T) {
	_, js := clusterJS(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	limits := MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 100, Replicas: 1}
	reconcileEventually(t, ctx, js, limits)
	target := queueTarget(t, DeviceEventsSubject(queueInstance, "acme", "sensor"))
	appendQueue(t, js, target, "accepted before HA")
	before, err := js.StreamInfo(target.Stream)
	require.NoError(t, err)

	limits.Replicas = 3
	reconcileEventually(t, ctx, js, limits)
	for _, lane := range MQTT5Lanes() {
		stream := MQTT5QueueStream(queueInstance, queueGeneration, lane)
		info, err := js.StreamInfo(stream)
		require.NoError(t, err)
		require.Equal(t, 3, info.Config.Replicas, "lane %s", lane)
		ci, err := js.ConsumerInfo(stream, MQTT5QueueDurable(queueInstance, queueGeneration, lane))
		require.NoError(t, err)
		require.Zero(t, ci.Config.Replicas, "lane %s reader inherits its queue's replicas", lane)
		require.EventuallyWithT(t, func(c *assert.CollectT) {
			ci, err := js.ConsumerInfo(stream, MQTT5QueueDurable(queueInstance, queueGeneration, lane))
			require.NoError(c, err)
			require.NotNil(c, ci.Cluster)
			require.Len(c, ci.Cluster.Replicas, 2, "lane %s reader runs on three servers", lane)
		}, 30*time.Second, 200*time.Millisecond)
	}
	bucket, err := js.StreamInfo(KvStreamName(MQTT5WorkerBucket(queueInstance, queueGeneration)))
	require.NoError(t, err)
	require.Equal(t, 3, bucket.Config.Replicas)
	after, err := js.StreamInfo(target.Stream)
	require.NoError(t, err)
	require.True(t, after.Created.Equal(before.Created))
	got, err := js.GetMsg(target.Stream, 1)
	require.NoError(t, err)
	require.Equal(t, "accepted before HA", string(got.Data))
}

// On the replicated broker: unread and in-flight records survive the reader's deletion AND a
// stream leader change; the next hook run reports the missing reader instead of recreating it,
// and a reader created afterwards recovers every record.
func TestMQTT5QueueRetainsRecordsThroughReaderDeletionAndLeaderChangeOnACluster(t *testing.T) {
	nc, js := clusterJS(t)
	limits := MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 100, Replicas: 3}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	reconcileEventually(t, ctx, js, limits)
	target := queueTarget(t, DeviceScopedSubject(queueInstance, "acme", SubjectCommandResponses, "sensor-1"))
	const n = 5
	for k := range n {
		appendQueue(t, js, target, fmt.Sprintf("c%d", k))
	}
	require.Len(t, readerFetch(t, js, MQTT5LaneResponses, 2), 2)
	require.NoError(t, js.DeleteConsumer(target.Stream, MQTT5QueueDurable(queueInstance, queueGeneration, MQTT5LaneResponses)))
	before, err := js.StreamInfo(target.Stream)
	require.NoError(t, err)
	require.NotNil(t, before.Cluster)
	_, err = nc.Request("$JS.API.STREAM.LEADER.STEPDOWN."+target.Stream, nil, 5*time.Second)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		info, err := js.StreamInfo(target.Stream)
		return err == nil && info.Cluster != nil && info.Cluster.Leader != "" && info.Cluster.Leader != before.Cluster.Leader
	}, 15*time.Second, 100*time.Millisecond, "the queue changed leader")
	require.ErrorIs(t, ReconcileMQTT5Topology(ctx, js, queueInstance, queueGeneration, limits, func(string, string, string) {}),
		ErrMQTT5TopologyIncident, "a missing reader is an incident")
	info, err := js.StreamInfo(target.Stream)
	require.NoError(t, err)
	require.EqualValues(t, n, info.State.Msgs, "reader deletion and a leader change lost accepted records")
	recreateReader(t, js, MQTT5LaneResponses)
	got := readerFetch(t, js, MQTT5LaneResponses, n)
	require.Len(t, got, n)
	for k, m := range got {
		require.Equal(t, fmt.Sprintf("c%d", k), string(m.Data))
	}
}
