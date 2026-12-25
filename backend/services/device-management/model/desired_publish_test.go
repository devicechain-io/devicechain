// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/streams"
	dctest "github.com/devicechain-io/dc-microservice/test"
	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

type desiredPublishFunc func(context.Context) DesiredPublishOutcome

func (f desiredPublishFunc) PublishDesiredConfiguration(ctx context.Context, _ string, _ *DeviceConfigurationRevision) DesiredPublishOutcome {
	return f(ctx)
}

// Use the actual writer and delay its bytes in transit. The test publisher below
// supplies the transport outcome at the model boundary.
func desiredBroker(t *testing.T) (*messaging.NatsManager, messaging.MessageWriter, *dctest.TCPProxy) {
	t.Helper()
	srv, err := natsserver.NewServer(&natsserver.Options{Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: dctest.JetStreamStoreDir(t)})
	require.NoError(t, err)
	go srv.Start()
	t.Cleanup(srv.Shutdown)
	require.True(t, srv.ReadyForConnections(10*time.Second))
	proxy := dctest.StartTCPProxy(t, srv.Addr().String())
	_, raw, err := net.SplitHostPort(proxy.Addr())
	require.NoError(t, err)
	port, err := strconv.Atoi(raw)
	require.NoError(t, err)
	ms := &core.Microservice{InstanceId: "desired", FunctionalArea: "device-management", Readiness: core.NewReadinessGate()}
	ms.InstanceConfiguration.Infrastructure.Nats.Hostname = "127.0.0.1"
	ms.InstanceConfiguration.Infrastructure.Nats.Port = uint32(srv.Addr().(*net.TCPAddr).Port)
	manager := messaging.NewNatsManager(ms, core.NewNoOpLifecycleCallbacks(), func(*messaging.NatsManager) error { return nil })
	require.NoError(t, manager.Initialize(t.Context()))
	ms.InstanceConfiguration.Infrastructure.Nats.Port = uint32(port)
	require.NoError(t, manager.Start(t.Context()))
	t.Cleanup(func() { _ = manager.Stop(context.Background()) })
	writer, err := manager.NewWriter(streams.DeviceDesired)
	require.NoError(t, err)
	require.Eventually(t, func() bool { return messaging.DeviceConnForTesting(t, writer) != nil }, 5*time.Second, time.Millisecond)
	return manager, writer, proxy
}

func loseDesiredPubAck(t *testing.T, publish context.Context, tenant string, rev *DeviceConfigurationRevision, writer messaging.MessageWriter, proxy *dctest.TCPProxy) *nats.RawStreamMsg {
	t.Helper()
	message, err := DesiredConfigurationMessage(publish, rev)
	require.NoError(t, err)
	conn := messaging.DeviceConnForTesting(t, writer)
	proxy.DropReplies()
	attempt, end := context.WithTimeout(publish, 250*time.Millisecond)
	defer end()
	_, refused, err := messaging.WriteTracked(attempt, writer, "d-arid", message)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.False(t, refused)
	proxy.Release()
	js, err := conn.JetStream()
	require.NoError(t, err)
	msg, err := js.GetLastMsg(messaging.StreamName("desired", streams.DeviceDesired),
		messaging.DeviceScopedSubject("desired", tenant, streams.DeviceDesired, "d-arid"))
	require.NoError(t, err, "the broker stored the request whose PubAck was lost")
	require.Equal(t, message.Value, msg.Data)
	return msg
}

func TestDesiredPublishOffOnlyCallsPublisher(t *testing.T) {
	require.False(t, control.Enforced || attributeClaimsEnabled || routeExclusionEnabled)
	// No database, RPC clients or local accounting. Even an uncertain
	// result must require just the one existing publish.
	ctx := core.WithTenant(t.Context(), "acme")
	calls := 0
	api := &Api{DeviceDesiredPublisher: desiredPublishFunc(func(got context.Context) DesiredPublishOutcome {
		require.Same(t, ctx, got)
		calls++
		return DesiredPublishUnknown
	})}
	require.NoError(t, api.sendDesiredConfiguration(ctx, "dev", &DeviceConfigurationRevision{}))
	require.Equal(t, 1, calls)
}
