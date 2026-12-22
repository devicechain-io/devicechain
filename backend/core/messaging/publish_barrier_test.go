// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

// heldLink forwards client connections to a broker. While held, it keeps what the
// client sends, as a stalled network does, and delivers it on release even if the
// client has closed that socket and connected again.
type heldLink struct {
	net.Listener
	mu   sync.Mutex
	gate chan struct{}
}

func (l *heldLink) hold() (release func()) {
	gate := make(chan struct{})
	l.mu.Lock()
	defer l.mu.Unlock()
	l.gate = gate
	return func() { close(gate) }
}

// pass lets connections made from now on through, leaving the held ones held.
func (l *heldLink) pass() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.gate = nil
}

func startHeldLink(t *testing.T, broker string) *heldLink {
	t.Helper()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	l := &heldLink{Listener: listener}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			client, err := listener.Accept()
			if err != nil {
				return
			}
			server, err := net.Dial("tcp4", broker)
			if err != nil {
				_ = client.Close()
				continue
			}
			go func() { _, _ = io.Copy(client, server); _ = client.Close() }()
			go func() {
				defer server.Close()
				buf := make([]byte, 4096)
				var gate chan struct{}
				for {
					n, err := client.Read(buf)
					if gate == nil {
						l.mu.Lock()
						gate = l.gate
						l.mu.Unlock()
					}
					if gate != nil {
						<-gate
					}
					if _, werr := server.Write(buf[:n]); werr != nil || err != nil {
						return
					}
				}
			}()
		}
	}()
	return l
}

func TestBrokerNameFollowsBoot(t *testing.T) {
	addr, ca := startLivenessBroker(t, false)
	m := managerAt(t, addr, ca)
	ms := m.Microservice
	t.Setenv("DC_OWNER_POD_NAME", "publisher")
	ms.BrokerBootID = "process-key"
	for range 2 {
		require.NoError(t, m.ExecuteInitialize(t.Context()))
		conn := m.Conn()
		t.Cleanup(m.closeConn)
		require.Equal(t, ms.FunctionalArea+"/process-key", conn.Opts.Name)
		require.True(t, conn.Opts.IgnoreDiscoveredServers)
		require.NoError(t, conn.ForceReconnect())
		require.Eventually(t, func() bool { return conn.IsConnected() && conn.Stats().Reconnects > 0 }, 10*time.Second, 5*time.Millisecond)
		require.Equal(t, ms.FunctionalArea+"/process-key", conn.Opts.Name)
		require.True(t, conn.Opts.IgnoreDiscoveredServers)
		m.closeConn()
		// A replacement keeps the process-owned metrics registry.
		m = &NatsManager{Microservice: ms, metrics: m.metrics}
	}
}

func TestPublishBarrierIgnoresALaterSocket(t *testing.T) {
	srv := startEmbeddedServer(t)
	link := startHeldLink(t, srv.Addr().String())
	observer, err := nats.Connect(srv.ClientURL())
	require.NoError(t, err)
	t.Cleanup(observer.Close)
	sub, err := observer.SubscribeSync("late")
	require.NoError(t, err)
	require.NoError(t, observer.Flush())

	conn, err := nats.Connect("nats://"+link.Addr().String(), nats.MaxReconnects(-1), nats.ReconnectWait(10*time.Millisecond))
	require.NoError(t, err)
	t.Cleanup(conn.Close)
	writer := &natsWriter{nmgr: &NatsManager{nc: conn}}
	clear := func(b PublishBarrier) bool {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		return b.Clear(ctx)
	}
	require.True(t, clear(DevicePublishBarrier(writer)), "the same socket proves its own writes")

	release := link.hold()
	held := DevicePublishBarrier(writer)
	require.NoError(t, conn.Publish("late", []byte("command")))
	require.Eventually(t, func() bool { n, err := conn.Buffered(); return err == nil && n == 0 }, 5*time.Second, time.Millisecond)
	// Let the link read the publish before the socket goes away.
	probe, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	require.False(t, held.Clear(probe), "no PONG can arrive while the link holds the publish")
	link.pass()
	require.NoError(t, conn.ForceReconnect())
	require.Eventually(t, func() bool { return conn.IsConnected() && conn.Stats().Reconnects > 0 }, 10*time.Second, 5*time.Millisecond)
	require.NoError(t, conn.FlushTimeout(5*time.Second), "the new socket answers")
	require.True(t, held.Unprovable())
	require.False(t, clear(held), "the new socket answered for a publish still travelling on the old one")
	require.True(t, clear(DevicePublishBarrier(writer)))
	release()
	msg, err := sub.NextMsg(5 * time.Second)
	require.NoError(t, err, "the old socket's publish must still reach the broker")
	require.Equal(t, "command", string(msg.Data))
	require.False(t, clear(held))
}

// beforePing runs a step after the barrier has checked the socket and before its PING is
// sent: the client reads the context's deadline first, and only then takes its lock.
type beforePing struct {
	context.Context
	step func()
}

func (c beforePing) Deadline() (time.Time, bool) {
	c.step()
	return c.Context.Deadline()
}

func TestPublishBarrierRefusesASocketReplacedDuringTheRoundTrip(t *testing.T) {
	link := startHeldLink(t, startEmbeddedServer(t).Addr().String())
	conn, err := nats.Connect("nats://"+link.Addr().String(), nats.MaxReconnects(-1), nats.ReconnectWait(10*time.Millisecond))
	require.NoError(t, err)
	t.Cleanup(conn.Close)
	t.Cleanup(link.hold()) // The old socket never delivers while the test runs.
	barrier := DevicePublishBarrier(&natsWriter{nmgr: &NatsManager{nc: conn}})
	require.NoError(t, conn.Publish("late", []byte("command")))
	require.Eventually(t, func() bool { n, err := conn.Buffered(); return err == nil && n == 0 }, 5*time.Second, time.Millisecond)

	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	var replaced sync.Once
	var checked bool
	require.False(t, barrier.Clear(beforePing{ctx, func() {
		replaced.Do(func() {
			checked = barrier.sameSocket()
			link.pass()
			require.NoError(t, conn.ForceReconnect())
			require.Eventually(t, func() bool { return conn.IsConnected() && conn.Stats().Reconnects > 0 }, 10*time.Second, 5*time.Millisecond)
		})
	}}), "the PONG came from a socket that never carried the publish")
	require.True(t, checked, "the socket must be replaced only after the first check passed")
	require.NoError(t, ctx.Err(), "the round trip must have been answered, not timed out")
	require.NoError(t, conn.FlushTimeout(5*time.Second))
}

func TestPublishBarrierCoversTheReconnectBuffer(t *testing.T) {
	srv := startBroker(t)
	port := srv.Addr().(*net.TCPAddr).Port
	conn, err := nats.Connect(srv.ClientURL(), nats.MaxReconnects(-1), nats.ReconnectWait(10*time.Millisecond))
	require.NoError(t, err)
	t.Cleanup(conn.Close)
	srv.Shutdown()
	srv.WaitForShutdown()
	require.Eventually(t, conn.IsReconnecting, 5*time.Second, time.Millisecond)
	barrier := DevicePublishBarrier(&natsWriter{nmgr: &NatsManager{nc: conn}})
	require.NoError(t, conn.Publish("buffered", nil))
	require.False(t, barrier.Clear(t.Context()), "still in the buffer")
	startBrokerOnPort(t, port)
	require.Eventually(t, conn.IsConnected, 15*time.Second, 5*time.Millisecond)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	require.True(t, barrier.Clear(ctx))
	require.False(t, DevicePublishBarrier(&natsWriter{nmgr: &NatsManager{}}).Clear(ctx), "no connection, no proof")
}
