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
	"github.com/stretchr/testify/require"
)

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
	require.NoError(t, js.DeleteConsumer(target.Stream, MQTT5QueueDurable(queueInstance, MQTT5LaneResponses)))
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
