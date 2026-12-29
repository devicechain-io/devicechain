// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package messaging

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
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
		{"device-management", streams.DeviceDesired},
		{"update-management", streams.DeviceDesired},
		{"device-management", streams.GatewayDesired},
	} {
		t.Run(tc.area, func(t *testing.T) {
			const tenant, device = "acme", "pump"
			manager, writer, proxy, sweeper := publisherBehindProxy(t, tc.area, tc.suffix)
			ms := manager.Microservice
			conn := DevicePublishBarrier(writer).conn
			js, err := testJetStream(sweeper)
			require.NoError(t, err)
			stream := StreamName(ms.InstanceId, tc.suffix)
			subject := DeviceScopedSubject(ms.InstanceId, tenant, tc.suffix, device)

			send := func(ctx context.Context, msg Message) error {
				return writer.WriteToDevice(ctx, device, msg)
			}
			if tc.suffix == streams.GatewayDesired {
				subject = GatewayDesiredSubject(ms.InstanceId, tenant, "gw", device)
				send = func(ctx context.Context, msg Message) error {
					_, _, err := WriteGatewayDesiredTracked(ctx, writer, "gw", device, msg)
					return err
				}
			}
			tenantCtx := core.WithTenant(t.Context(), tenant)
			require.NoError(t, send(tenantCtx, Message{Value: []byte("before purge")}))
			ctx, cancel := context.WithTimeout(tenantCtx, 400*time.Millisecond)
			defer cancel()
			// Cut the publishing service off inside the send, before nats.go
			// can queue its request. Keep the broker reachable for the sweeper.
			cut := sync.OnceFunc(func() {
				proxy.cut()
				require.Eventually(t, conn.IsReconnecting, time.Second, time.Millisecond)
			})
			sendErr := send(beforeDeadline{ctx, cut}, Message{Value: []byte("late")})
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
	js, err := testJetStream(peer)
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

func TestDeviceOutcomesWaitForBrokerRestart(t *testing.T) {
	b, m := publishingBroker(t, outagePolicy{})
	writers := map[string]MessageWriter{}
	for _, suffix := range []string{streams.DeviceDesired, streams.CommandResponses} {
		w, err := m.NewWriter(suffix)
		require.NoError(t, err)
		if suffix == streams.CommandResponses {
			require.Nil(t, w.(*natsWriter).device)
		} else {
			conn := awaitDeviceConn(t, w)
			require.Same(t, m.device.nc, conn)
		}
		writers[suffix] = w
	}
	b.clients = append(b.clients, m.device.nc)
	b.down(t)
	results := make(chan error, len(writers))
	for suffix, w := range writers {
		go func() {
			results <- w.WriteToDevice(orderedCtx(), "pump", Message{Value: []byte(suffix)})
		}()
	}
	// Outlast all three quick attempts of a downlink adapter.
	select {
	case err := <-results:
		t.Fatalf("outcome returned before the broker restarted: %v", err)
	case <-time.After(time.Second):
	}
	b.up(t)
	for range writers {
		require.NoError(t, <-results)
	}
	for suffix := range writers {
		stream := StreamName(m.Microservice.InstanceId, suffix)
		info, err := m.js.StreamInfo(stream)
		require.NoError(t, err)
		require.EqualValues(t, 1, info.State.Msgs)
		msg, err := m.js.GetMsg(stream, 1)
		require.NoError(t, err)
		require.Equal(t, suffix, string(msg.Data))
	}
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
			for _, area := range s.Writers {
				if !slices.Contains(owners, area) {
					owners = append(owners, area)
				}
			}
		}
	}
	require.ElementsMatch(t, []string{"command-delivery", "device-management", "update-management"}, owners)
	m, _, _, _ := publisherBehindProxy(t, "event-sources", streams.CommandResponses)
	_, err := m.NewWriter(streams.InboundEvents)
	require.NoError(t, err)
	require.Nil(t, m.device)
	_, w, _, _ := publisherBehindProxy(t, "command-delivery", streams.DeviceCommands)
	require.Negative(t, awaitDeviceConn(t, w).Opts.ReconnectBufSize)
}

func TestDesiredCancelWaitsBehindAssignment(t *testing.T) {
	m, assignment, proxy, observer := publisherBehindProxy(t, "update-management", streams.DeviceDesired)
	cancel, err := m.NewWriter(streams.DeviceDesired)
	require.NoError(t, err)
	conn := awaitDeviceConn(t, assignment)
	stream := StreamName(m.Microservice.InstanceId, streams.DeviceDesired)
	// Answer the requests ourselves to hold the first PubAck after recovery.
	require.NoError(t, m.js.DeleteStream(stream))
	sub, err := observer.SubscribeSync(StreamSubject(m.Microservice.InstanceId, streams.DeviceDesired))
	require.NoError(t, err)
	require.NoError(t, observer.Flush())
	proxy.cut()
	require.Eventually(t, conn.IsReconnecting, time.Second, time.Millisecond)
	done := make(chan error, 2)
	go func() {
		barrier, refused, err := WriteTracked(orderedCtx(), assignment, "pump", Message{Value: []byte("assign")})
		if err == nil && (refused || barrier != DevicePublishBarrier(assignment)) {
			err = fmt.Errorf("assignment did not capture the sending socket after reconnect")
		}
		done <- err
	}()
	proxy.open()
	first, err := sub.NextMsg(4 * time.Second)
	require.NoError(t, err)
	require.Equal(t, "assign", string(first.Data))
	go func() { done <- cancel.WriteToDevice(orderedCtx(), "pump", Message{Value: []byte("cancel")}) }()
	early, err := sub.NextMsg(250 * time.Millisecond)
	require.ErrorIs(t, err, nats.ErrTimeout, "cancel reached the wire before the assignment PubAck: %v", early)
	// A second device can complete while pump still has no PubAck.
	other := make(chan error, 1)
	go func() { other <- cancel.WriteToDevice(orderedCtx(), "fan", Message{Value: []byte("fan")}) }()
	fan, err := sub.NextMsg(time.Second)
	require.NoError(t, err, "a different device waited for pump")
	require.Equal(t, "fan", string(fan.Data))
	require.NoError(t, fan.Respond([]byte(fmt.Sprintf(`{"stream":%q,"seq":3}`, stream))))
	require.NoError(t, <-other)
	require.NoError(t, first.Respond([]byte(fmt.Sprintf(`{"stream":%q,"seq":1}`, stream))))
	second, err := sub.NextMsg(time.Second)
	require.NoError(t, err)
	require.Equal(t, "cancel", string(second.Data))
	require.NoError(t, second.Respond([]byte(fmt.Sprintf(`{"stream":%q,"seq":2}`, stream))))
	for range 2 {
		require.NoError(t, <-done)
	}
}

func TestDesiredQueuePreservesSendBudget(t *testing.T) {
	m, w, _, observer := publisherBehindProxy(t, "update-management", streams.DeviceDesired)
	awaitDeviceConn(t, w)
	stream := StreamName(m.Microservice.InstanceId, streams.DeviceDesired)
	require.NoError(t, m.js.DeleteStream(stream))
	subject := DeviceScopedSubject(m.Microservice.InstanceId, orderedTenant, streams.DeviceDesired, "pump")
	sub, err := observer.SubscribeSync(subject)
	require.NoError(t, err)
	require.NoError(t, observer.Flush())
	done := make(chan error, 3)
	for i, body := range []string{"first", "second", "third"} {
		go func() { done <- w.WriteToDevice(orderedCtx(), "pump", Message{Value: []byte(body)}) }()
		require.Eventually(t, func() bool {
			m.device.desiredMu.Lock()
			defer m.device.desiredMu.Unlock()
			turn := m.device.desired[subject]
			return turn != nil && turn.queue.Len() == i+1
		}, time.Second, time.Millisecond)
	}
	ctx, cancel := context.WithCancel(orderedCtx())
	cancel()
	require.ErrorIs(t, w.WriteToDevice(ctx, "pump", Message{}), context.Canceled)
	for i, body := range []string{"first", "second", "third"} {
		msg, err := sub.NextMsg(time.Second)
		require.NoErrorf(t, err, "%s push never sent", body)
		require.Equal(t, body, string(msg.Data))
		if i < 2 {
			// Both waits together are shorter than the queue ceiling.
			_, err := sub.NextMsg(2 * time.Second)
			require.ErrorIs(t, err, nats.ErrTimeout)
		}
		require.NoError(t, msg.Respond([]byte(fmt.Sprintf(`{"stream":%q,"seq":%d}`, stream, i+1))))
	}
	for range 3 {
		require.NoError(t, <-done)
	}
	require.Empty(t, m.device.desired)
}

// Answer synchronous requests on the synctest clock, respecting the actual
// request deadline so spending the send budget in the queue fails the test.
func (j *latencyJetStream) PublishMsg(msg *nats.Msg, opts ...nats.PubOpt) (*nats.PubAck, error) {
	ctx := opts[0].(nats.ContextOpt)
	if string(msg.Data) == "stuck" {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(j.latency):
		return &nats.PubAck{Stream: "desired"}, nil
	}
}

func TestDesiredSharedTurnFIFO(t *testing.T) {
	m, w, _, _ := publisherBehindProxy(t, "update-management", streams.DeviceDesired)
	m.device.js = &latencyJetStream{latency: time.Second}
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		// One device never gets a PubAck. The other has two matching
		// offers, then a cancel that a later matching offer must not pass.
		var wg sync.WaitGroup
		for _, tc := range []struct {
			device, body string
			want         time.Duration
		}{
			{"fan", "stuck", publishWait},
			{"pump", "assign", time.Second},
			{"pump", "assign", time.Second},
			{"pump", "cancel", 2 * time.Second},
			{"pump", "assign", 3 * time.Second},
		} {
			wg.Go(func() {
				err := w.WriteToDevice(orderedCtx(), tc.device, Message{Value: []byte(tc.body)})
				var wantErr error
				if tc.body == "stuck" {
					wantErr = nats.ErrTimeout
				}
				if elapsed := time.Since(start); elapsed != tc.want || err != wantErr {
					t.Errorf("%s %s finished at %v (%v), want %v (%v)", tc.device, tc.body, elapsed, err, tc.want, wantErr)
				}
			})
			synctest.Wait()
		}
		wg.Wait()
	})
	require.Empty(t, m.device.desired)
}

func TestParallelOTAOffers(t *testing.T) {
	m, w, _, _ := publisherBehindProxy(t, "update-management", streams.DeviceDesired)
	const ack = 4 * time.Second
	const components = 8
	m.device.js = &latencyJetStream{latency: ack}
	for _, second := range []string{"fan", "pump"} {
		t.Run("pump-"+second, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				done := make(chan time.Duration, 2)
				// Sync and enable each send a serial list before reading again.
				for _, device := range []string{"pump", second} {
					go func() {
						ctx := orderedCtx()
						for i := range components {
							msg := Message{Value: []byte(fmt.Sprintf("component-%d", i))}
							if err := w.WriteToDevice(ctx, device, msg); err != nil {
								t.Errorf("%s: %v", device, err)
							}
						}
						done <- time.Since(start)
					}()
					synctest.Wait()
				}
				first, last := <-done, <-done
				t.Logf("eight offers per reader, 4s PubAck: %v and %v", first, last)
				require.Equal(t, components*ack, first)
				require.Equal(t, components*ack, last)
				require.Empty(t, m.device.desired)
			})
		})
	}
}

// A holder that never gets its PubAck releases the turn at the publish timeout,
// and the next offer to the same device then goes through.
func TestDesiredStuckHolderHandsTurnOn(t *testing.T) {
	m, w, _, _ := publisherBehindProxy(t, "update-management", streams.DeviceDesired)
	m.device.js = &latencyJetStream{latency: time.Second}
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		var wg sync.WaitGroup
		for _, tc := range []struct {
			body string
			want time.Duration
			err  error
		}{
			{"stuck", publishWait, nats.ErrTimeout},
			{"assign", publishWait + time.Second, nil},
		} {
			wg.Go(func() {
				err := w.WriteToDevice(orderedCtx(), "pump", Message{Value: []byte(tc.body)})
				if elapsed := time.Since(start); elapsed != tc.want || err != tc.err {
					t.Errorf("%s finished at %v (%v), want %v (%v)", tc.body, elapsed, err, tc.want, tc.err)
				}
			})
			synctest.Wait()
		}
		wg.Wait()
	})
	require.Empty(t, m.device.desired)
}

// The turn is keyed by tenant as well as device: a stuck holder in one tenant
// leaves a device of the same name in another tenant alone.
func TestDesiredTurnIsPerTenant(t *testing.T) {
	m, w, _, _ := publisherBehindProxy(t, "update-management", streams.DeviceDesired)
	m.device.js = &latencyJetStream{latency: time.Second}
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		var wg sync.WaitGroup
		for _, tc := range []struct {
			tenant, body string
			want         time.Duration
			err          error
		}{
			{orderedTenant, "stuck", publishWait, nats.ErrTimeout},
			{"other-tenant", "assign", time.Second, nil},
		} {
			wg.Go(func() {
				ctx := core.WithTenant(context.Background(), tc.tenant)
				err := w.WriteToDevice(ctx, "pump", Message{Value: []byte(tc.body)})
				if elapsed := time.Since(start); elapsed != tc.want || err != tc.err {
					t.Errorf("%s/%s finished at %v (%v), want %v (%v)", tc.tenant, tc.body, elapsed, err, tc.want, tc.err)
				}
			})
			synctest.Wait()
		}
		wg.Wait()
	})
	require.Empty(t, m.device.desired)
}

func TestDesiredContentionBoundsSerialConsumers(t *testing.T) {
	m, w, _, _ := publisherBehindProxy(t, "update-management", streams.DeviceDesired)
	const ack = 4 * time.Second
	m.device.js = &latencyJetStream{latency: ack}
	synctest.Test(t, func(t *testing.T) {
		const components = 8
		start := time.Now()
		// A concurrent assignment puts the second consumer behind two
		// PubAcks. Two serial loops alone would never exhaust a turn wait.
		assignment := make(chan error, 1)
		go func() { assignment <- w.WriteToDevice(orderedCtx(), "pump", Message{}) }()
		synctest.Wait()

		// The sync and enable readers each offer all eight components
		// before fetching the next tenant's message.
		handled := make(chan time.Duration, 2)
		for _, name := range []string{"sync", "enable"} {
			reader := &scriptedReader{steps: []step{{msg: Message{Subject: orderedTenant}}, {msg: Message{Subject: "other"}}}}
			go RunConsumer(t.Context(), reader, core.NewReadPacer(nil, name), func(msg Message) bool {
				ctx := core.WithTenant(t.Context(), msg.Subject)
				if msg.Subject == "other" {
					handled <- time.Since(start)
					return true
				}
				for i := range components {
					joined := time.Now()
					barrier, refused, err := WriteTracked(ctx, w, "pump", Message{Value: []byte(fmt.Sprintf("%s-%d", name, i))})
					if elapsed := time.Since(joined); elapsed > ack+5*time.Second {
						t.Errorf("%s component %d took %v, exceeded main plus five seconds", name, i, elapsed)
					}
					if err != nil || refused || barrier != DevicePublishBarrier(w) {
						t.Errorf("%s component %d lost its send or socket proof: refused=%v err=%v", name, i, refused, err)
					}
				}
				return true
			})
			synctest.Wait()
		}
		time.Sleep(5 * time.Second) // sleep-ok: reach the bypass on the synctest clock
		synctest.Wait()
		subject := DeviceScopedSubject(m.Microservice.InstanceId, orderedTenant, streams.DeviceDesired, "pump")
		// The turn is written under desiredMu by the writers still running.
		m.device.desiredMu.Lock()
		turn := m.device.desired[subject]
		require.NotNil(t, turn)
		queued, front := turn.queue.Len(), turn.queue.Front().Value.(*desiredGroup).offer
		m.device.desiredMu.Unlock()
		require.Equal(t, 1, queued, "after five seconds the second consumer still waits behind the holder")
		require.Equal(t, "sync-0", front, "bypass released the sync reader's turn")
		require.NoError(t, <-assignment)
		first, last := <-handled, <-handled
		require.Less(t, first, last, "the other tenant must pass before both offers finish")
		require.LessOrEqual(t, last, components*(ack+5*time.Second))
		synctest.Wait()
		m.device.desiredMu.Lock()
		idle := len(m.device.desired)
		m.device.desiredMu.Unlock()
		require.Zero(t, idle)
	})
}

type countingJetStream struct {
	*latencyJetStream
	sent atomic.Int64
}

func (j *countingJetStream) PublishMsg(m *nats.Msg, o ...nats.PubOpt) (*nats.PubAck, error) {
	j.sent.Add(1)
	return j.latencyJetStream.PublishMsg(m, o...)
}

// The check runs when the device's turn has come, not when the caller asked: what it sees is what holds
// at the send. A refusal sends nothing and is known to have sent nothing.
func TestTheSendCheckRunsAfterTheDevicesTurn(t *testing.T) {
	testDesiredTurn(t, "update-management", streams.DeviceDesired)
}

func TestGatewayDesiredTurn(t *testing.T) {
	testDesiredTurn(t, "device-management", streams.GatewayDesired)
}

func testDesiredTurn(t *testing.T, area, suffix string) {
	m, w, _, _ := publisherBehindProxy(t, area, suffix)
	send := func(msg Message) (bool, error) {
		if suffix == streams.DeviceDesired {
			_, refused, err := WriteTracked(orderedCtx(), w, "pump", msg)
			return refused, err
		}
		_, refused, err := WriteGatewayDesiredTracked(orderedCtx(), w, "gw", "pump", msg)
		return refused, err
	}
	js := &countingJetStream{latencyJetStream: &latencyJetStream{latency: time.Second}}
	m.device.js = js
	var stopped atomic.Bool // the check runs on the sender's goroutine
	refusal := errors.New("stopped")
	check := func() error {
		if stopped.Load() {
			return refusal
		}
		return nil
	}
	synctest.Test(t, func(t *testing.T) {
		var wg sync.WaitGroup
		wg.Go(func() {
			if _, err := send(Message{Value: []byte("first")}.WithSendCheck(check)); err != nil {
				t.Errorf("an allowed message was not sent: %v", err)
			}
		})
		synctest.Wait()
		wg.Go(func() {
			notSent, err := send(Message{Value: []byte("second")}.WithSendCheck(check))
			if !errors.Is(err, refusal) || !notSent {
				t.Errorf("got notSent=%v err=%v", notSent, err)
			}
		})
		synctest.Wait()
		stopped.Store(true) // while the second waits for its turn
		wg.Wait()
	})
	require.EqualValues(t, 1, js.sent.Load())
}
