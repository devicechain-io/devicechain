// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"net"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/streams"
	dctest "github.com/devicechain-io/dc-microservice/test"
	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/stretchr/testify/require"
)

type desiredPublishFunc func(context.Context) DesiredPublishResult

func (f desiredPublishFunc) PublishDesiredConfiguration(ctx context.Context, _ string, _ *DeviceConfigurationRevision) DesiredPublishResult {
	return f(ctx)
}

func desiredPublishFixture(t *testing.T) (*Api, context.Context) {
	t.Helper()
	api, ctx := configTestApi(t)
	api.desiredPublishes = &desiredPublishBoot{}
	old := routeExclusionEnabled
	routeExclusionEnabled = true
	t.Cleanup(func() { routeExclusionEnabled = old })
	return api, ctx
}

// Use the actual writer and delay its bytes in transit. The test publisher below
// supplies the transport outcome at the model boundary.
func desiredBroker(t *testing.T) (messaging.MessageWriter, *dctest.TCPProxy) {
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
	return writer, proxy
}

func TestDesiredCancellationAndDelayedRequestPreventSettlement(t *testing.T) {
	api, ctx := desiredPublishFixture(t)
	writer, proxy := desiredBroker(t)
	conn := messaging.DeviceConnForTesting(t, writer)
	proxy.Drop()
	proxy.Sever()
	require.Eventually(t, conn.IsReconnecting, 5*time.Second, time.Millisecond)

	caller, cancel := context.WithCancel(ctx)
	defer cancel()
	api.DeviceDesiredPublisher = desiredPublishFunc(func(publish context.Context) DesiredPublishResult {
		cancel()
		require.NoError(t, publish.Err(), "the writer can still enqueue after cancellation")
		require.ErrorIs(t, api.checkDesiredSettlement("acme"), errControlDeferred, "in flight")
		// Recover while the call still owns its turn. A lost answer on
		// the returning socket must leave that socket in the veto.
		write, stop := context.WithTimeout(publish, 5*time.Second)
		defer stop()
		proxy.Release()
		proxy.Sever()
		require.NoError(t, conn.ForceReconnect())
		require.Eventually(t, conn.IsConnected, 10*time.Second, time.Millisecond)
		proxy.Hold(time.Second)
		attempt, end := context.WithTimeout(write, 250*time.Millisecond)
		defer end()
		barrier, refused, err := messaging.WriteTracked(attempt, writer, "dev", messaging.Message{Value: []byte("revision")})
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.False(t, refused)
		require.True(t, barrier == messaging.DevicePublishBarrier(writer))
		return DesiredPublishResult{Outcome: DesiredPublishUnknown, Barrier: barrier}
	})
	require.NoError(t, api.sendDesiredConfiguration(caller, "dev", &DeviceConfigurationRevision{Revision: 1}))
	require.Positive(t, proxy.Pending(), "the actual request is still buffered in transit")
	require.Negative(t, conn.Opts.ReconnectBufSize)
	early, end := context.WithTimeout(ctx, 50*time.Millisecond)
	defer end()
	api.desiredPublishes.probe(early, "acme")
	require.ErrorIs(t, api.checkDesiredSettlement("acme"), errControlDeferred,
		"the transaction ended but the delayed request can still arrive")
	require.NoError(t, api.checkDesiredSettlement("peer"))

	proxy.Release()
	require.Eventually(t, conn.IsConnected, 15*time.Second, time.Millisecond)
	require.ErrorIs(t, api.checkDesiredSettlement("acme"), errControlDeferred, "reconnect alone proves nothing")
	probe, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	api.desiredPublishes.probe(probe, "acme")
	require.NoError(t, api.checkDesiredSettlement("acme"), "PONG on the socket that sent the delayed request")
	js, err := conn.JetStream()
	require.NoError(t, err)
	msg, err := js.GetLastMsg(messaging.StreamName("desired", streams.DeviceDesired),
		messaging.DeviceScopedSubject("desired", "acme", streams.DeviceDesired, "dev"))
	require.NoError(t, err)
	require.Equal(t, "revision", string(msg.Data))
}

func TestDesiredReplacedSocketNeverClearsEntry(t *testing.T) {
	api, ctx := desiredPublishFixture(t)
	api = NewApi(api.RDB)
	processBoot := api.desiredPublishes
	const tenant = "replaced-socket"
	t.Cleanup(func() {
		processBoot.mu.Lock()
		defer processBoot.mu.Unlock()
		delete(processBoot.tenants, tenant)
	})
	ctx = core.WithTenant(ctx, tenant)
	writer, _ := desiredBroker(t)
	conn := messaging.DeviceConnForTesting(t, writer)
	barrier := messaging.DevicePublishBarrier(writer)
	caller, cancel := context.WithCancel(ctx)
	defer cancel()
	api.DeviceDesiredPublisher = desiredPublishFunc(func(context.Context) DesiredPublishResult {
		cancel()
		return DesiredPublishResult{Outcome: DesiredSentAndFlushed, Barrier: barrier}
	})
	require.NoError(t, api.sendDesiredConfiguration(caller, "dev", &DeviceConfigurationRevision{}))
	require.ErrorIs(t, api.checkDesiredSettlement(tenant), errControlDeferred, "detached success after caller cancellation")
	require.NoError(t, conn.ForceReconnect())
	require.Eventually(t, func() bool { return conn.IsConnected() && barrier.Unprovable() }, 10*time.Second, time.Millisecond)
	require.NoError(t, conn.FlushTimeout(5*time.Second), "the replacement answers")

	// Rebuilding the API or swapping writers cannot drop this boot's obligations.
	replacement := NewApi(api.RDB)
	require.Same(t, processBoot, replacement.desiredPublishes)
	expired, stop := context.WithTimeout(ctx, 0)
	defer stop()
	replacement.desiredPublishes.probe(expired, tenant)
	require.ErrorIs(t, replacement.checkDesiredSettlement(tenant), errControlDeferred)
	probe, stopProbe := context.WithTimeout(ctx, 5*time.Second)
	defer stopProbe()
	replacement.desiredPublishes.probe(probe, tenant)
	require.ErrorIs(t, replacement.checkDesiredSettlement(tenant), errControlDeferred, "a new socket cannot answer for the old one")
}

// FlushWithContext reads its deadline just before sending the PING.
// Simulate a second uncertain handoff after the probe took its snapshot.
type desiredProbeContext struct {
	context.Context
	once sync.Once
	step func()
}

func (c *desiredProbeContext) Deadline() (time.Time, bool) {
	c.once.Do(c.step)
	return c.Context.Deadline()
}

func TestDesiredProbePreservesConcurrentFailure(t *testing.T) {
	api, ctx := desiredPublishFixture(t)
	writer, _ := desiredBroker(t)
	boot := api.desiredPublishes
	fail := func() {
		boot.enter("acme")
		boot.finish("acme", DesiredPublishResult{Barrier: messaging.DevicePublishBarrier(writer)})
	}
	fail()
	probe, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var raced bool
	boot.probe(&desiredProbeContext{Context: probe, step: func() {
		raced = true
		fail()
	}}, "acme")
	require.True(t, raced)
	require.ErrorIs(t, api.checkDesiredSettlement("acme"), errControlDeferred)
	boot.probe(probe, "acme")
	require.NoError(t, api.checkDesiredSettlement("acme"))
}

func TestDesiredPublishOutcomes(t *testing.T) {
	api, ctx := desiredPublishFixture(t)
	send := func(outcome DesiredPublishOutcome) {
		api.DeviceDesiredPublisher = desiredPublishFunc(func(context.Context) DesiredPublishResult {
			return DesiredPublishResult{Outcome: outcome}
		})
		require.NoError(t, api.sendDesiredConfiguration(ctx, "dev", &DeviceConfigurationRevision{}))
	}
	send(DesiredNotSent)
	send(DesiredSentAndFlushed)
	require.NoError(t, api.checkDesiredSettlement("acme"))
	send(DesiredPublishUnknown)
	send(DesiredSentAndFlushed)
	require.ErrorIs(t, api.checkDesiredSettlement("acme"), errControlDeferred, "later success proves nothing")
	early, end := context.WithTimeout(ctx, 50*time.Millisecond)
	defer end()
	api.desiredPublishes.probe(early, "acme")
	require.ErrorIs(t, api.checkDesiredSettlement("acme"), errControlDeferred, "a missing barrier cannot clear")
}

func TestDesiredPublishOffOnlyCallsPublisher(t *testing.T) {
	require.False(t, control.Enforced || attributeClaimsEnabled || routeExclusionEnabled)
	// No database, RPC clients or local accounting. Even an uncertain
	// result must require just the one existing publish.
	ctx := core.WithTenant(t.Context(), "acme")
	calls := 0
	api := &Api{DeviceDesiredPublisher: desiredPublishFunc(func(got context.Context) DesiredPublishResult {
		require.Same(t, ctx, got)
		calls++
		return DesiredPublishResult{}
	})}
	require.NoError(t, api.sendDesiredConfiguration(ctx, "dev", &DeviceConfigurationRevision{}))
	require.Equal(t, 1, calls)
}
