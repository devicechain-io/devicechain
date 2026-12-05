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

func TestMQTT5ReconciliationRaisesExistingStreamReplicas(t *testing.T) {
	servers := dctest.StartJetStreamCluster(t, 3)
	nc, err := nats.Connect(servers[0].ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	js, err := nc.JetStream()
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	limits := MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 100, Replicas: 1}
	require.Eventually(t, func() bool {
		return EnsureMQTT5Queues(ctx, js, queueInstance, limits) == nil &&
			EnsureMQTT5DecisionStream(ctx, js, queueInstance, 1) == nil
	}, 20*time.Second, 100*time.Millisecond)
	target, ok := MQTT5QueueFor(queueInstance, DeviceEventsSubject(queueInstance, "acme", "sensor"), false)
	require.True(t, ok)
	appendQueue(t, js, target, "accepted before HA")
	before, err := js.StreamInfo(target.Stream)
	require.NoError(t, err)

	limits.Replicas = 3
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		check, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		found, err := AdoptMQTT5Queue(check, js, queueInstance, MQTT5LaneReports, limits.Replicas)
		require.NoError(c, err)
		require.True(c, found)
		info, err := js.StreamInfo(MQTT5QueueStream(queueInstance, MQTT5LaneReports), nats.Context(check))
		require.NoError(c, err)
		require.Equal(c, 3, info.Config.Replicas)
	}, 30*time.Second, 200*time.Millisecond)
	for _, lane := range MQTT5Lanes() {
		require.EventuallyWithT(t, func(c *assert.CollectT) {
			check, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			info, err := EnsureMQTT5Queue(check, js, queueInstance, lane, limits)
			require.NoError(c, err, "lane %s", lane)
			require.Equal(c, 3, info.Config.Replicas, "lane %s", lane)
		}, 30*time.Second, 200*time.Millisecond)
	}
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		check, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		require.NoError(c, EnsureMQTT5DecisionStream(check, js, queueInstance, limits.Replicas))
		ledger, err := js.StreamInfo(MQTT5DecisionStream(queueInstance), nats.Context(check))
		require.NoError(c, err)
		require.Equal(c, 3, ledger.Config.Replicas)
	}, 30*time.Second, 200*time.Millisecond)
	after, err := js.StreamInfo(target.Stream)
	require.NoError(t, err)
	require.True(t, after.Created.Equal(before.Created))
	got, err := js.GetMsg(target.Stream, 1)
	require.NoError(t, err)
	require.Equal(t, "accepted before HA", string(got.Data))
}

// On the replicated broker: unread and in-flight records survive the reader's deletion AND a
// stream leader change before the reader is recreated.
func TestMQTT5QueueRetainsRecordsThroughReaderDeletionAndLeaderChangeOnACluster(t *testing.T) {
	servers := dctest.StartJetStreamCluster(t, 3)
	nc, err := nats.Connect(servers[0].ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	js, err := nc.JetStream()
	require.NoError(t, err)
	limits := MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 100, Replicas: 3}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	require.Eventually(t, func() bool { return EnsureMQTT5Queues(ctx, js, queueInstance, limits) == nil },
		20*time.Second, 200*time.Millisecond)
	target, _ := MQTT5QueueFor(queueInstance, DeviceScopedSubject(queueInstance, "acme", SubjectCommandResponses, "sensor-1"), false)
	const n = 5
	for k := range n {
		appendQueue(t, js, target, fmt.Sprintf("c%d", k))
	}
	require.Len(t, readerFetch(t, js, MQTT5LaneResponses, 2), 2)
	require.NoError(t, js.DeleteConsumer(target.Stream, queueReaderName(t, js, MQTT5LaneResponses)))
	before, err := js.StreamInfo(target.Stream)
	require.NoError(t, err)
	require.NotNil(t, before.Cluster)
	_, err = nc.Request("$JS.API.STREAM.LEADER.STEPDOWN."+target.Stream, nil, 5*time.Second)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		info, err := js.StreamInfo(target.Stream)
		return err == nil && info.Cluster != nil && info.Cluster.Leader != "" && info.Cluster.Leader != before.Cluster.Leader
	}, 15*time.Second, 100*time.Millisecond, "the queue changed leader")
	require.Eventually(t, func() bool { return EnsureMQTT5Queues(ctx, js, queueInstance, limits) == nil },
		20*time.Second, 200*time.Millisecond)
	got := readerFetch(t, js, MQTT5LaneResponses, n)
	require.Len(t, got, n)
	for k, m := range got {
		require.Equal(t, fmt.Sprintf("c%d", k), string(m.Data))
	}
}
