// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/streams"
	dctest "github.com/devicechain-io/dc-microservice/test"
	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

func TestTokenReuseStageRequiresRetainedMessagesGone(t *testing.T) {
	srv, err := natsserver.NewServer(&natsserver.Options{
		Host: "127.0.0.1", Port: -1, JetStream: true, NoLog: true, NoSigs: true,
		StoreDir: dctest.JetStreamStoreDir(t), JetStreamMaxStore: dctest.JetStreamMaxStore,
	})
	require.NoError(t, err)
	go srv.Start()
	require.True(t, srv.ReadyForConnections(10*time.Second))
	t.Cleanup(srv.Shutdown)
	conn, err := nats.Connect(srv.ClientURL())
	require.NoError(t, err)
	t.Cleanup(conn.Close)
	js, err := conn.JetStream()
	require.NoError(t, err)
	const instance = "token-drain-test"
	ctx := context.Background()
	name := messaging.StreamName(instance, streams.DeviceEventsCapture)
	config := &nats.StreamConfig{Name: name, Subjects: []string{"capture.>"}}
	_, err = js.AddStream(config)
	require.NoError(t, err)
	first, err := js.Publish("capture.test", []byte("before the cut"))
	require.NoError(t, err)

	cut, err := captureTokenReuseStage(ctx, js, tokenReuseStageStreams(instance, nil, 0))
	require.NoError(t, err)
	durable := messaging.DurableName(instance, "event-sources", streams.DeviceEventsCapture)
	consumer := &nats.ConsumerConfig{Durable: durable, AckPolicy: nats.AckExplicitPolicy}
	_, err = js.AddConsumer(name, consumer)
	require.NoError(t, err)
	pull, err := js.PullSubscribe("", durable, nats.Bind(name, durable))
	require.NoError(t, err)
	msgs, err := pull.Fetch(1, nats.MaxWait(time.Second))
	require.NoError(t, err)
	require.Len(t, msgs, 1)
	require.NoError(t, msgs[0].AckSync())
	drained, err := cut(ctx)
	require.NoError(t, err)
	require.False(t, drained, "an ACK on a retained message allows a recreated durable to replay it")

	require.NoError(t, js.DeleteConsumer(name, durable))
	drained, err = cut(ctx)
	require.NoError(t, err)
	require.False(t, drained, "a missing durable leaves retained messages replayable")

	_, err = js.Publish("capture.test", []byte("after the cut"))
	require.NoError(t, err)
	require.NoError(t, js.DeleteMsg(name, first.Sequence))
	drained, err = cut(ctx)
	require.NoError(t, err)
	require.True(t, drained, "only messages through the cut need to be gone")

	require.NoError(t, js.DeleteStream(name))
	_, err = js.AddStream(config)
	require.NoError(t, err)
	_, err = js.Publish("capture.test", []byte("sequence reused in new stream"))
	require.NoError(t, err)
	drained, err = cut(ctx)
	require.Error(t, err)
	require.False(t, drained)
}

func TestTokenReuseCutsIncludeEveryConfiguredShard(t *testing.T) {
	const instance = "token-drain-test"
	shards := &config.NatsShardGroupsConfiguration{Count: 3, Suffixes: []string{streams.InboundEvents}}
	inbound := []string{
		messaging.StreamName(instance, streams.InboundEvents),
		messaging.StreamName(instance, messaging.GroupSuffix(streams.InboundEvents, 1)),
		messaging.StreamName(instance, messaging.GroupSuffix(streams.InboundEvents, 2)),
	}
	require.Equal(t, inbound, tokenReuseStageStreams(instance, shards, 2))
	require.Equal(t, inbound, tokenReuseStageStreams(instance, shards, 3))
	require.Equal(t, []string{
		messaging.StreamName(instance, streams.IntegrationUplinks),
		messaging.StreamName(instance, streams.DeviceReports),
	}, tokenReuseStageStreams(instance, shards, 1))
}
