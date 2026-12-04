// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
	dctest "github.com/devicechain-io/dc-microservice/test"
	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

func TestCheckRouteRequiresCompatibleHandoffWorkers(t *testing.T) {
	const instance = "inst-handoff"
	broker, err := natsserver.NewServer(&natsserver.Options{
		Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: dctest.JetStreamStoreDir(t),
	})
	require.NoError(t, err)
	go broker.Start()
	t.Cleanup(broker.Shutdown)
	require.True(t, broker.ReadyForConnections(5*time.Second))
	nc, err := nats.Connect(broker.ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	js, err := nc.JetStream()
	require.NoError(t, err)
	_, err = js.CreateKeyValue(&nats.KeyValueConfig{Bucket: messaging.LockBucketName(instance), TTL: 30 * time.Second})
	require.NoError(t, err)
	require.NoError(t, messaging.EnsureMQTT5Queues(t.Context(), js, instance,
		messaging.MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 100}))
	cfg := DefaultConfig()
	cfg.Instance = instance
	srv, err := New(cfg, nc, &CalloutAuthorizer{})
	require.NoError(t, err)
	t.Cleanup(srv.Close)
	_, err = srv.ServeSessionControl()
	require.NoError(t, err)

	probe := func(context.Context) error { return nil }
	require.Error(t, srv.CheckRoute(t.Context(), probe))
	require.False(t, srv.RouteReady())

	sub, err := messaging.QueueSubscribeSynced(nc, messaging.MQTT5HandoffHealthSubject(instance), "", func(msg *nats.Msg) {
		_ = msg.Respond([]byte(messaging.MQTT5HandoffMode(false)))
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sub.Unsubscribe() })
	require.NoError(t, srv.CheckRoute(t.Context(), probe))
	require.True(t, srv.RouteReady())
}
