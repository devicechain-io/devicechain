// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/streams"
	dctest "github.com/devicechain-io/dc-microservice/test"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

// Neither the periodic check nor the reconnect callback observes CONNECTED.
// Age each outage independently, then run the late callback during the second.
func TestConsecutiveShortPublishOutages(t *testing.T) {
	b, m := publishingBroker(t, outagePolicy{})
	watch := m.nc.Opts.CustomDialer.(*publisherWatch)
	reconnected := m.nc.Opts.ReconnectedCB
	m.nc.SetReconnectHandler(nil)
	for i := range 2 {
		b.down(t)
		require.NoError(t, m.nc.Publish("outage.short", []byte("pending")))
		watch.mu.Lock()
		watch.timer.Stop()
		watch.start = watch.start.Add(-59 * time.Minute)
		watch.mu.Unlock()
		if i == 1 {
			reconnected(m.nc)
			watch.check()
		}
		b.up(t)
		require.NoError(t, m.nc.ForceReconnect())
		waitFor(t, "reconnect or premature closure", func() bool { return m.nc.IsConnected() || m.nc.IsClosed() })
		require.True(t, m.nc.IsConnected(), "outage %d", i+1)
		require.NoError(t, m.nc.FlushTimeout(time.Second))
	}
	require.NoError(t, m.Microservice.Live())
}

func TestFailedHandshakeDoesNotEndPublishOutage(t *testing.T) {
	b, m := publishingBroker(t, outagePolicy{})
	addr := b.srv.Addr().String()
	bufferPublish(t, b, m)
	watch := m.nc.Opts.CustomDialer.(*publisherWatch)
	watch.mu.Lock()
	watch.start = watch.start.Add(-59 * time.Minute)
	start := watch.start
	watch.mu.Unlock()
	ln, err := net.Listen("tcp", addr)
	require.NoError(t, err)
	defer ln.Close()
	require.NoError(t, ln.(*net.TCPListener).SetDeadline(time.Now().Add(5*time.Second)))
	require.NoError(t, m.nc.ForceReconnect())
	conn, err := ln.Accept()
	require.NoError(t, err)
	require.NoError(t, conn.Close()) // TCP succeeded, NATS handshake did not.
	require.NoError(t, ln.Close())
	waitFor(t, "failed handshake", func() bool { return m.nc.Stats().Reconnects > 0 && m.nc.IsReconnecting() })
	watch.mu.Lock()
	got := watch.start
	watch.mu.Unlock()
	require.Equal(t, start, got)
}

// Exercise the socket directly so an early Close cannot mask a missing write check.
func TestExpiredPublisherSocketRefusesWrite(t *testing.T) {
	b, m := publishingBroker(t, outagePolicy{})
	bufferPublish(t, b, m)
	watch := m.nc.Opts.CustomDialer.(*publisherWatch)
	watch.mu.Lock()
	watch.timer.Stop()
	watch.start = watch.start.Add(-2 * time.Hour)
	watch.mu.Unlock()
	client, peer := net.Pipe()
	defer client.Close()
	defer peer.Close()
	require.NoError(t, client.SetWriteDeadline(time.Now().Add(time.Second)))
	socket := publisherSocket{Conn: client, watch: watch}
	n, err := socket.Write([]byte("expired"))
	require.ErrorIs(t, err, net.ErrClosed)
	require.Zero(t, n)
	require.Eventually(t, m.nc.IsClosed, 3*time.Second, 5*time.Millisecond)
}

func TestPublishQueueWaitThenShortOutage(t *testing.T) {
	b, m := publishingBroker(t, outagePolicy{})
	w := newAsync(t, m, 1, false)
	defer w.Close()
	// Hold the sole ordered window slot until the next submission has
	// queued and the broker has gone away.
	firstDone := make(chan error, 1)
	release := make(chan struct{})
	defer close(release)
	w.Submit(orderedCtx(), []Message{{Value: []byte("first")}}, func(err error) {
		firstDone <- err
		<-release
	})
	require.NoError(t, <-firstDone)
	done := make(chan error, 1)
	queued := Message{QueuedAt: time.Now().Add(-2 * time.Minute), Value: []byte("queued")}
	w.Submit(orderedCtx(), []Message{queued}, func(err error) { done <- err })
	b.down(t)
	release <- struct{}{}
	waitFor(t, "queued publish in reconnect buffer", func() bool {
		n, err := m.nc.Buffered()
		return err == nil && n > 0
	})
	// Two minutes queued plus 59 disconnected is allowed. The reconnect
	// deadline is independent of the earlier wait.
	watch := m.nc.Opts.CustomDialer.(*publisherWatch)
	watch.mu.Lock()
	watch.start = watch.start.Add(-59 * time.Minute)
	watch.mu.Unlock()
	b.up(t)
	require.NoError(t, m.nc.ForceReconnect())
	waitFor(t, "reconnect", m.nc.IsConnected)
	subject := ScopedSubject(m.Microservice.InstanceId, orderedTenant, streams.ResolvedEvents)
	ack, err := m.js.Publish(subject, []byte("after"))
	require.NoError(t, err)
	require.EqualValues(t, 3, ack.Sequence)
	second, err := m.js.GetMsg(ack.Stream, 2)
	require.NoError(t, err)
	require.Equal(t, "queued", string(second.Data))
	<-done
}

func TestOrderedWriterRejectsExpiredAdmission(t *testing.T) {
	_, m := publishingBroker(t, outagePolicy{})
	w := newOrdered(t, m, 1)
	defer w.Close()
	done := make(chan error, 1)
	w.Publish(orderedCtx(), Message{QueuedAt: time.Now().Add(-2 * time.Hour), Value: []byte("expired")}, func(err error) { done <- err })
	require.ErrorIs(t, <-done, context.DeadlineExceeded)
	subject := ScopedSubject(m.Microservice.InstanceId, orderedTenant, streams.ResolvedEvents)
	ack, err := m.js.Publish(subject, []byte("fresh"))
	require.NoError(t, err)
	require.EqualValues(t, 1, ack.Sequence)
}

func TestReplayOnlyOutageKeepsServiceLive(t *testing.T) {
	for _, principal := range []string{config.NatsReplayResolver, config.NatsReplayRequester} {
		t.Run(principal, func(t *testing.T) {
			_, m := publishingBroker(t, outagePolicy{})
			b := &outageBroker{port: -1, dir: dctest.JetStreamStoreDir(t)}
			b.start(t)
			t.Cleanup(func() { b.srv.Shutdown() })
			m.Microservice.InstanceConfiguration.Infrastructure.Nats.Port = uint32(b.port)
			m.Microservice.InstanceConfiguration.Infrastructure.Nats.Auth.AreaLogins = true
			t.Setenv(config.EnvNatsReplayUser, config.NatsLoginUser(principal, 1))
			t.Setenv(config.EnvNatsReplayPassword, "test")
			m.outage.limit = 300 * time.Millisecond
			replay, err := m.OpenReplayConnection(principal)
			require.NoError(t, err)
			defer replay.Close()
			b.clients = []*nats.Conn{replay.nc}
			b.down(t)
			require.Never(t, replay.nc.IsClosed, 500*time.Millisecond, 10*time.Millisecond)
			require.True(t, m.nc.IsConnected())
			require.NoError(t, m.Microservice.Live())
			b.up(t)
			require.NoError(t, replay.nc.ForceReconnect())
			waitFor(t, "replay recovery", replay.nc.IsConnected)
		})
	}
}
