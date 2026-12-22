// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/streams"
	dctest "github.com/devicechain-io/dc-microservice/test"
	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nkeys"
	"github.com/stretchr/testify/require"
)

func TestDevicePublishCannotReplayAfterTenantPurge(t *testing.T) {
	for _, tc := range []struct{ area, suffix string }{
		{"command-delivery", streams.DeviceCommands},
	} {
		t.Run(tc.area, func(t *testing.T) {
			const tenant, device = "acme", "pump"
			manager, writer, proxy, sweeper := publisherBehindProxy(t, tc.area, tc.suffix)
			ms := manager.Microservice
			conn := DevicePublishBarrier(writer).conn
			js, err := sweeper.JetStream()
			require.NoError(t, err)
			stream := StreamName(ms.InstanceId, tc.suffix)
			subject := DeviceScopedSubject(ms.InstanceId, tenant, tc.suffix, device)

			tenantCtx := core.WithTenant(t.Context(), tenant)
			require.NoError(t, writer.WriteToDevice(tenantCtx, device, Message{Value: []byte("before purge")}))
			ctx, cancel := context.WithTimeout(tenantCtx, 400*time.Millisecond)
			defer cancel()
			// Cut the publishing service off inside the send, before nats.go
			// can queue its request. Keep the broker reachable for the sweeper.
			cut := sync.OnceFunc(func() {
				proxy.cut()
				require.Eventually(t, conn.IsReconnecting, time.Second, time.Millisecond)
			})
			sendErr := writer.WriteToDevice(beforeDeadline{ctx, cut}, device, Message{Value: []byte("late")})
			require.Error(t, sendErr)

			result, err := PurgeTenant(t.Context(), sweeper, ms.InstanceId, tenant, nil)
			require.NoError(t, err)
			require.EqualValues(t, 1, result.PerStream[stream], "the sweep removed the original message")
			proxy.open()
			require.Eventually(t, conn.IsConnected, 10*time.Second, 5*time.Millisecond)
			// The publisher's PONG comes after its reconnect buffer has flushed.
			require.NoError(t, conn.FlushTimeout(5*time.Second))
			msg, err := js.GetLastMsg(stream, subject)
			require.ErrorIs(t, err, nats.ErrMsgNotFound, "a failed publish reached the broker after purge: %+v", msg)
			if tc.suffix == streams.DeviceCommands {
				require.ErrorIs(t, sendErr, ErrDevicePublishUnavailable)
			} else {
				require.ErrorIs(t, sendErr, context.DeadlineExceeded)
			}
		})
	}
}

func awaitDeviceConn(t *testing.T, w MessageWriter) *nats.Conn {
	t.Helper()
	require.Eventually(t, func() bool { return DevicePublishBarrier(w).conn != nil }, 5*time.Second, time.Millisecond)
	return DevicePublishBarrier(w).conn
}

// Cut the service's connections while another replica remains online.
func publisherBehindProxy(t *testing.T, area, suffix string) (*NatsManager, MessageWriter, *cutProxy, *nats.Conn) {
	t.Helper()
	srv := startEmbeddedServer(t)
	proxy := newCutProxy(t, srv.Addr().String())
	ms := testMicroservice(t, srv, area)
	ms.InstanceConfiguration.Infrastructure.Nats.Port = uint32(proxy.port)
	m := NewNatsManager(ms, core.NewNoOpLifecycleCallbacks(), nil)
	require.NoError(t, m.Initialize(t.Context()))
	t.Cleanup(func() { _ = m.ExecuteTerminate(context.Background()) })
	w, err := m.NewWriter(suffix)
	require.NoError(t, err)
	if m.device != nil {
		awaitDeviceConn(t, w)
	}
	return m, w, proxy, evictConn(t, srv.ClientURL())
}

func TestTelemetrySurvivesShortDisconnect(t *testing.T) {
	m, _, proxy, _ := publisherBehindProxy(t, "event-sources", streams.DeviceReports)
	w, err := m.NewWriter(streams.InboundEvents)
	require.NoError(t, err)
	proxy.cut()
	require.Eventually(t, m.nc.IsReconnecting, time.Second, time.Millisecond)
	result := make(chan error, 1)
	go func() { result <- w.WriteMessages(orderedCtx(), Message{Value: []byte("sample-42")}) }()
	require.Eventually(t, func() bool {
		n, err := m.nc.Buffered()
		return err == nil && n > 0
	}, time.Second, time.Millisecond, "telemetry never entered the main reconnect buffer")
	proxy.open()
	require.NoError(t, <-result)
	stream := StreamName(m.Microservice.InstanceId, streams.InboundEvents)
	msg, err := m.js.GetMsg(stream, 1)
	require.NoError(t, err)
	require.Equal(t, "sample-42", string(msg.Data))
}

func TestAckSurvivesShortDisconnect(t *testing.T) {
	m, _, proxy, peer := publisherBehindProxy(t, "outbound-connectors", streams.CommandResponses)
	js, err := peer.JetStream()
	require.NoError(t, err)
	_, err = js.AddStream(&nats.StreamConfig{Name: "ACTIONS", Subjects: []string{"actions"}})
	require.NoError(t, err)
	sub, err := m.js.PullSubscribe("actions", "sink", nats.ManualAck())
	require.NoError(t, err)
	_, err = js.Publish("actions", []byte("completed"))
	require.NoError(t, err)
	msgs, err := sub.Fetch(1, nats.MaxWait(3*time.Second))
	require.NoError(t, err)
	msg := NewConsumedMessage("actions", msgs[0].Data, 1, nil, natsAck{nm: msgs[0]})
	proxy.cut()
	require.Eventually(t, m.nc.IsReconnecting, time.Second, time.Millisecond)
	require.NoError(t, msg.Ack())
	proxy.open()
	require.Eventually(t, func() bool {
		info, err := js.ConsumerInfo("ACTIONS", "sink")
		return err == nil && info.AckFloor.Stream == 1 && info.NumAckPending == 0
	}, 10*time.Second, 20*time.Millisecond)
}

func TestCredentialEvictionSurvivesShortDisconnect(t *testing.T) {
	m, _, proxy, peer := publisherBehindProxy(t, "device-management", streams.DeviceDesired)
	b := m.NewEvictionBroadcast(DeviceCredentialCacheName)
	other := newEvictionBroadcast(peer, b.Subject(), DeviceCredentialCacheName, m.metrics)
	var evicted evictionRecorder
	require.NoError(t, other.Subscribe(evicted.apply))
	proxy.cut()
	require.Eventually(t, m.nc.IsReconnecting, time.Second, time.Millisecond)
	require.NoError(t, b.Publish("acme", []string{"42"}))
	proxy.open()
	require.Equal(t, []CacheEviction{{Tenant: "acme", Keys: []string{"42"}}}, evicted.waitFor(t, 1))
}

// No callout responder runs. Only a static APP login in auth_users can
// connect. Two slots leave room for exactly the main and device connections.
func TestDevicePublisherUsesServiceLoginAndTLS(t *testing.T) {
	issuer, err := nkeys.CreateAccount()
	require.NoError(t, err)
	pub, err := issuer.PublicKey()
	require.NoError(t, err)
	dir := dctest.JetStreamStoreDir(t)
	conf := filepath.Join(dir, "nats.conf")
	require.NoError(t, os.WriteFile(conf, []byte(fmt.Sprintf(`
listen: "127.0.0.1:-1"
max_connections: 2
jetstream { store_dir: %q }
accounts {
  APP: { jetstream: enabled, users: [{user: dc_service, password: %s}] }
}
authorization {
  auth_callout { issuer: %q, auth_users: [dc_service], account: APP }
}
`, dir, idServicePassword, pub)), 0600))
	opts, err := natsserver.ProcessConfigFile(conf)
	require.NoError(t, err)
	cert, ca := selfSignedServerCert(t)
	opts.TLS, opts.TLSTimeout = true, 5
	opts.TLSConfig = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	srv, err := natsserver.NewServer(opts)
	require.NoError(t, err)
	go srv.Start()
	t.Cleanup(srv.Shutdown)
	require.True(t, srv.ReadyForConnections(10*time.Second))

	m := managerAt(t, srv.Addr().(*net.TCPAddr), string(ca))
	m.connectWait = 3 * time.Second
	auth := &m.Microservice.InstanceConfiguration.Infrastructure.Nats.Auth
	auth.User, auth.Password = "dc_service", idServicePassword
	m.Microservice.BrokerBootID = "boot"
	t.Setenv("DC_OWNER_POD_NAME", "publisher")
	require.NoError(t, m.Initialize(t.Context()))
	t.Cleanup(func() { _ = m.ExecuteTerminate(context.Background()) })
	require.Nil(t, m.device)
	w, err := m.NewWriter(streams.DeviceCommands)
	require.NoError(t, err)
	conn := awaitDeviceConn(t, w)
	require.NotSame(t, m.Conn(), conn)
	require.Equal(t, m.Conn().Opts.Name, conn.Opts.Name)
	require.Equal(t, m.Conn().Opts.InboxPrefix, conn.Opts.InboxPrefix)
	require.True(t, conn.Opts.IgnoreDiscoveredServers)
	require.NoError(t, w.WriteToDevice(orderedCtx(), "pump", Message{Value: []byte("command")}))
	other, err := m.NewWriter(streams.CommandResponses)
	require.NoError(t, err)
	require.Nil(t, other.(*natsWriter).device)
	require.NoError(t, m.ExecuteTerminate(t.Context()))
	require.True(t, conn.IsClosed())
	require.True(t, m.Conn().IsClosed())
	require.NoError(t, m.Microservice.Live())
}

// Every declared response producer must retain the main client's reconnect
// behavior, including a completed outcome that outlives its caller.
func TestCommandResponsesKeepMainBuffer(t *testing.T) {
	for _, area := range []string{"event-sources", "lwm2m-ingest", "outbound-connectors", "sparkplug-ingest"} {
		t.Run(area, func(t *testing.T) {
			m, w, proxy, _ := publisherBehindProxy(t, area, streams.CommandResponses)
			require.Nil(t, m.device)
			proxy.cut()
			require.Eventually(t, m.nc.IsReconnecting, time.Second, time.Millisecond)
			ctx, cancel := context.WithTimeout(orderedCtx(), 200*time.Millisecond)
			defer cancel()
			err := w.WriteToDevice(ctx, "pump", Message{Value: []byte("completed")})
			require.ErrorIs(t, err, context.DeadlineExceeded)
			proxy.open()
			require.Eventually(t, m.nc.IsConnected, 10*time.Second, 5*time.Millisecond)
			require.NoError(t, m.nc.FlushTimeout(time.Second))
			stream := StreamName(m.Microservice.InstanceId, streams.CommandResponses)
			msg, err := m.js.GetMsg(stream, 1)
			require.NoError(t, err)
			require.Equal(t, "completed", string(msg.Data))
		})
	}
}

func TestDeviceConnectionOwners(t *testing.T) {
	var owners []string
	for _, s := range streams.All {
		if s.DeviceReconnect == streams.RefuseOnReconnect {
			owners = append(owners, s.Writers...)
		}
	}
	require.ElementsMatch(t, []string{"command-delivery"}, owners)
	m, _, _, _ := publisherBehindProxy(t, "event-sources", streams.CommandResponses)
	_, err := m.NewWriter(streams.InboundEvents)
	require.NoError(t, err)
	require.Nil(t, m.device)
	_, w, _, _ := publisherBehindProxy(t, "command-delivery", streams.DeviceCommands)
	require.Negative(t, awaitDeviceConn(t, w).Opts.ReconnectBufSize)
}
