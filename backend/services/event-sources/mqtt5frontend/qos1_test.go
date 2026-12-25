// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend

import (
	"context"
	"io"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/messaging"
	dctest "github.com/devicechain-io/dc-microservice/test"
	"github.com/eclipse/paho.golang/packets"
	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

const qos1Instance, qos1Generation, qos1Tenant = "inst-q", "7", "acme"

var (
	qos1Subject = messaging.DeviceEventsSubject(qos1Instance, qos1Tenant, "sensor")
	qos1Stamp   = time.Date(2026, 12, 10, 0, 0, 0, 123, time.UTC)
)

type qos1Auth Grant

// DownlinkMode answers SHADOW, the mode of a tenant that was never activated. A listener that
// fences downlinks refuses an authorizer without it.
func (a qos1Auth) DownlinkMode(context.Context, string) (control.Mode, error) {
	return control.ModeShadow, nil
}

func (a qos1Auth) Authorize(context.Context, string, []byte, string) (*Grant, error) {
	grant := Grant(a)
	return &grant, nil
}

func qos1Broker(t *testing.T, jetStream bool) (*natsserver.Server, *nats.Conn) {
	t.Helper()
	opts := &natsserver.Options{Host: "127.0.0.1", Port: -1, JetStream: jetStream}
	if jetStream {
		opts.StoreDir = dctest.JetStreamStoreDir(t)
	}
	broker, err := natsserver.NewServer(opts)
	require.NoError(t, err)
	go broker.Start()
	t.Cleanup(broker.Shutdown)
	require.True(t, broker.ReadyForConnections(5*time.Second))
	nc, err := nats.Connect(broker.ClientURL(), nats.NoReconnect())
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	return broker, nc
}

func qos1Topology(t *testing.T, nc *nats.Conn, maxMsgs int64, replicas int) nats.JetStreamContext {
	t.Helper()
	js, err := nc.JetStream()
	require.NoError(t, err)
	limits := messaging.MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: maxMsgs, Replicas: replicas}
	require.NoError(t, messaging.ReconcileMQTT5Topology(t.Context(), js, qos1Instance, qos1Generation, limits, func(string, string, string) {}))
	return js
}

func qos1Listener(t *testing.T, app *nats.Conn, queue *qos1Queue, grant qos1Auth, configure ...func(*Server)) (*Server, string) {
	t.Helper()
	cfg := DefaultConfig()
	cfg.Instance, cfg.RawUplinks = qos1Instance, true
	srv, err := New(cfg, app, grant)
	require.NoError(t, err)
	t.Cleanup(srv.Close)
	srv.qos1 = queue
	for _, apply := range configure {
		apply(srv)
	}
	until := time.Now().Add(time.Minute)
	srv.leaseUntil.Store(&until)
	srv.qos1FleetUntil.Store(&until)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = srv.Serve(ln) }()
	return srv, ln.Addr().String()
}

func qos1Probe(ctx context.Context) error { return ctx.Err() }

func qos1Connect(t *testing.T, addr string, reason byte) net.Conn {
	t.Helper()
	return qos1ConnectDevice(t, addr, qos1Tenant, "sensor", reason, 1)
}

func qos1ConnectDevice(t *testing.T, addr, tenant, device string, reason, maximum byte) net.Conn {
	t.Helper()
	socket, err := net.DialTimeout("tcp", addr, 5*time.Second)
	require.NoError(t, err)
	t.Cleanup(func() { _ = socket.Close() })
	require.NoError(t, socket.SetDeadline(time.Now().Add(5*time.Second)))
	id, err := messaging.DeviceClientID(qos1Instance, tenant, device)
	require.NoError(t, err)
	cp := packets.NewControlPacket(packets.CONNECT)
	in := cp.Content.(*packets.Connect)
	in.ClientID, in.CleanStart, in.KeepAlive = id, true, 30
	_, err = cp.WriteTo(socket)
	require.NoError(t, err)
	cp, err = packets.ReadPacket(socket)
	require.NoError(t, err)
	ack := cp.Content.(*packets.Connack)
	require.Equal(t, reason, ack.ReasonCode)
	if reason == packets.ConnackSuccess {
		require.NotNil(t, ack.Properties.MaximumQOS)
		require.Equal(t, maximum, *ack.Properties.MaximumQOS)
		if maximum == 1 {
			require.NotNil(t, ack.Properties.ReceiveMaximum)
			require.EqualValues(t, 1, *ack.Properties.ReceiveMaximum)
		}
	}
	return socket
}

func qos1Publish(t *testing.T, socket net.Conn, id uint16, subject, body string) {
	t.Helper()
	qos1Send(t, socket, id, subject, body, false)
}

func qos1Send(t *testing.T, socket net.Conn, id uint16, subject, body string, dup bool) {
	t.Helper()
	p := &packets.Publish{QoS: 1, PacketID: id, Topic: SubjectToTopic(subject), Payload: []byte(body), Duplicate: dup,
		Properties: &packets.Properties{ContentType: "application/octet-stream"}}
	_, err := p.WriteTo(socket)
	require.NoError(t, err)
}

func qos1Ack(t *testing.T, socket net.Conn, id uint16, code byte) {
	t.Helper()
	cp, err := packets.ReadPacket(socket)
	require.NoError(t, err)
	require.Equal(t, byte(packets.PUBACK), cp.Type)
	ack := cp.Content.(*packets.Puback)
	require.Equal(t, id, ack.PacketID)
	require.Equal(t, code, ack.ReasonCode)
}

func qos1Target(t *testing.T, subject string) messaging.MQTT5QueueTarget {
	t.Helper()
	target, ok := messaging.MQTT5QueueFor(qos1Instance, qos1Generation, subject, true)
	require.True(t, ok)
	return target
}

type observedQueueJS struct {
	nats.JetStreamContext
	publish func(*nats.Msg, ...nats.PubOpt) (*nats.PubAck, error)
}

func (j *observedQueueJS) PublishMsg(msg *nats.Msg, opts ...nats.PubOpt) (*nats.PubAck, error) {
	if strings.Contains(msg.Subject, ".mqtt5-retry.") {
		return j.JetStreamContext.PublishMsg(msg, opts...)
	}
	return j.publish(msg, opts...)
}

func TestQoS1WaitsForStorageAndKeepsRecordIdentityThroughReaderDeletion(t *testing.T) {
	_, app := qos1Broker(t, false)
	_, preview := qos1Broker(t, true)
	js := qos1Topology(t, preview, 100, 1)
	target := qos1Target(t, qos1Subject)
	appMessages, err := app.SubscribeSync(qos1Subject)
	require.NoError(t, err)
	require.NoError(t, app.Flush())
	infoRequests, err := preview.SubscribeSync("$JS.API.STREAM.INFO.>")
	require.NoError(t, err)
	queueSubject := messaging.MQTT5QueueAppendSubject(qos1Instance, target.Lane, qos1Tenant)
	queueRequests, err := preview.SubscribeSync(queueSubject)
	require.NoError(t, err)
	require.NoError(t, preview.Flush())
	atAppend, release := make(chan struct{}), make(chan struct{})
	observed := &observedQueueJS{JetStreamContext: js}
	var started atomic.Bool
	observed.publish = func(msg *nats.Msg, opts ...nats.PubOpt) (*nats.PubAck, error) {
		if started.CompareAndSwap(false, true) {
			close(atAppend)
			select {
			case <-release:
			case <-t.Context().Done():
				return nil, t.Context().Err()
			}
		}
		return js.PublishMsg(msg, opts...)
	}
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	queue := &qos1Queue{js: observed, generation: qos1Generation, handoffReady: func() bool { return true }}
	srv, addr := qos1Listener(t, app, queue, qos1Auth{Tenant: qos1Tenant, TenantIncarnation: qos1Stamp, Pub: []string{qos1Subject}})
	require.NoError(t, srv.probeRoute(t.Context(), qos1Probe))
	for range int(messaging.MQTT5LaneCount) + 1 {
		_, err := infoRequests.NextMsg(time.Second)
		require.NoError(t, err, "the periodic probe must sample each enabled lane")
	}
	socket := qos1Connect(t, addr, packets.ConnackSuccess)
	qos1Publish(t, socket, 11, qos1Subject, "first")
	select {
	case <-atAppend:
	case <-time.After(3 * time.Second):
		t.Fatal("publish did not reach the Preview queue")
	}
	require.NoError(t, socket.SetReadDeadline(time.Now().Add(50*time.Millisecond)))
	_, err = packets.ReadPacket(socket)
	require.ErrorIs(t, err, os.ErrDeadlineExceeded)
	// A different socket can still deliver QoS 0 while the durable append is stalled.
	live := qos1ConnectDevice(t, addr, qos1Tenant, "another", packets.ConnackSuccess, 1)
	_, err = (&packets.Publish{Topic: SubjectToTopic(qos1Subject), Payload: []byte("live"),
		Properties: &packets.Properties{}}).WriteTo(live)
	require.NoError(t, err)
	gotLive, err := appMessages.NextMsg(time.Second)
	require.NoError(t, err)
	require.Equal(t, "live", string(gotLive.Data))
	require.NoError(t, socket.SetReadDeadline(time.Now().Add(5*time.Second)))
	close(release)
	qos1Ack(t, socket, 11, packets.PubackSuccess)
	qos1Publish(t, socket, 11, qos1Subject, "first") // reuse is legal after PUBACK, even for identical bytes
	qos1Ack(t, socket, 11, packets.PubackSuccess)
	for range 2 {
		request, err := queueRequests.NextMsg(time.Second)
		require.NoError(t, err)
		require.Equal(t, target.Stream, request.Header.Get(nats.ExpectedStreamHdr))
	}
	_, err = infoRequests.NextMsg(50 * time.Millisecond)
	require.ErrorIs(t, err, nats.ErrTimeout, "publishing must never request stream info")
	_, err = appMessages.NextMsg(50 * time.Millisecond)
	require.ErrorIs(t, err, nats.ErrTimeout)

	durable := messaging.MQTT5QueueDurable(qos1Instance, qos1Generation, target.Lane)
	fetch := func() []*nats.Msg {
		reader, err := js.PullSubscribe("", durable, nats.Bind(target.Stream, durable))
		require.NoError(t, err)
		defer reader.Unsubscribe()
		records, err := reader.Fetch(2, nats.MaxWait(time.Second))
		require.NoError(t, err)
		return records
	}
	first := fetch()
	require.NoError(t, js.DeleteConsumer(target.Stream, durable))
	_, err = js.AddConsumer(target.Stream, messaging.MQTT5QueueReaderConfig(qos1Instance, qos1Generation, target.Lane))
	require.NoError(t, err)
	redelivered := fetch()
	var ids []string
	for i, msg := range redelivered {
		require.Equal(t, []byte("first"), msg.Data)
		require.Equal(t, queueSubject, msg.Subject)
		require.Equal(t, qos1Subject, msg.Header.Get(messaging.MQTT5HeaderOriginalSubject))
		require.Equal(t, "1", msg.Header.Get(qosHeader))
		require.NotEmpty(t, msg.Header.Get(originHeader))
		require.NotEmpty(t, msg.Header.Get(propertiesHeader))
		require.Equal(t, qos1Stamp.Format(time.RFC3339Nano), msg.Header.Get(messaging.MQTT5HeaderTenantIncarnation))
		before, err := first[i].Metadata()
		require.NoError(t, err)
		after, err := msg.Metadata()
		require.NoError(t, err)
		id := messaging.MQTT5QueueDeliveryID(qos1Tenant, qos1Generation, target.Lane, after.Sequence.Stream)
		require.NotEmpty(t, id)
		require.Equal(t, messaging.MQTT5QueueDeliveryID(qos1Tenant, qos1Generation, target.Lane, before.Sequence.Stream), id)
		ids = append(ids, id)
	}
	require.NotEqual(t, ids[0], ids[1])
}

func TestQoS1RejectsUnconfirmedStorageReplies(t *testing.T) {
	_, app := qos1Broker(t, false)
	_, preview := qos1Broker(t, true)
	js := qos1Topology(t, preview, 100, 1)
	target := qos1Target(t, qos1Subject)
	seed, err := js.Publish(target.Subject, []byte("previous record"))
	require.NoError(t, err)
	for _, tc := range []struct {
		name string
		ack  *nats.PubAck
		err  error
	}{
		{"missing", nil, nil},
		{"wrong-stream", &nats.PubAck{Stream: "other", Sequence: seed.Sequence + 1}, nil},
		{"zero-sequence", &nats.PubAck{Stream: target.Stream}, nil},
		{"stale-sequence", &nats.PubAck{Stream: target.Stream, Sequence: seed.Sequence}, nil},
		{"duplicate", &nats.PubAck{Stream: target.Stream, Sequence: seed.Sequence + 1, Duplicate: true}, nil},
		{"timeout", nil, nats.ErrTimeout},
		{"other-store-error", nil, &nats.APIError{ErrorCode: 10077, Description: "store offline"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			observed := &observedQueueJS{JetStreamContext: js}
			observed.publish = func(*nats.Msg, ...nats.PubOpt) (*nats.PubAck, error) { return tc.ack, tc.err }
			queue := &qos1Queue{js: observed, generation: qos1Generation, handoffReady: func() bool { return true }}
			srv, addr := qos1Listener(t, app, queue, qos1Auth{Tenant: qos1Tenant, TenantIncarnation: qos1Stamp, Pub: []string{qos1Subject}})
			require.NoError(t, srv.probeRoute(t.Context(), qos1Probe))
			socket := qos1Connect(t, addr, packets.ConnackSuccess)
			qos1Publish(t, socket, 42, qos1Subject, tc.name)
			_, err := packets.ReadPacket(socket)
			require.ErrorIs(t, err, io.EOF, "the device must see no PUBACK for an ambiguous append")
		})
	}
}

func TestQoS1FullQueueRefusesInBand(t *testing.T) {
	_, app := qos1Broker(t, false)
	_, preview := qos1Broker(t, true)
	js := qos1Topology(t, preview, 1, 1)
	queue := &qos1Queue{js: js, generation: qos1Generation, handoffReady: func() bool { return true }}
	srv, addr := qos1Listener(t, app, queue, qos1Auth{Tenant: qos1Tenant, TenantIncarnation: qos1Stamp, Pub: []string{qos1Subject}})
	require.NoError(t, srv.probeRoute(t.Context(), qos1Probe))
	socket := qos1Connect(t, addr, packets.ConnackSuccess)
	qos1Publish(t, socket, 1, qos1Subject, "kept")
	qos1Ack(t, socket, 1, packets.PubackSuccess)
	qos1Publish(t, socket, 2, qos1Subject, "refused")
	qos1Ack(t, socket, 2, packets.PubackQuotaExceeded)
	require.NoError(t, srv.probeRoute(t.Context(), qos1Probe))
	require.True(t, srv.RouteReady(), "queue fullness must not interrupt CONNECT and QoS 0")
	qos1Publish(t, socket, 3, qos1Subject, "also refused")
	qos1Ack(t, socket, 3, packets.PubackQuotaExceeded)
	stored, err := js.GetMsg(qos1Target(t, qos1Subject).Stream, 1)
	require.NoError(t, err)
	require.Equal(t, []byte("kept"), stored.Data)
	require.EqualValues(t, 2, srv.Stats.QoS1QuotaRefused.Load())
}

func TestQoS1MapsStorageExhaustionToQuotaPUBACK(t *testing.T) {
	_, app := qos1Broker(t, false)
	_, preview := qos1Broker(t, true)
	js := qos1Topology(t, preview, 100, 1)
	target := qos1Target(t, qos1Subject)
	var calls atomic.Int32
	observed := &observedQueueJS{JetStreamContext: js}
	observed.publish = func(*nats.Msg, ...nats.PubOpt) (*nats.PubAck, error) {
		if calls.Add(1) == 1 {
			return nil, &nats.APIError{ErrorCode: 10047, Description: "insufficient storage resources available"}
		}
		return &nats.PubAck{Stream: target.Stream, Sequence: 1}, nil
	}
	queue := &qos1Queue{js: observed, generation: qos1Generation, handoffReady: func() bool { return true }}
	srv, addr := qos1Listener(t, app, queue, qos1Auth{Tenant: qos1Tenant, TenantIncarnation: qos1Stamp, Pub: []string{qos1Subject}})
	require.NoError(t, srv.probeRoute(t.Context(), qos1Probe))
	socket := qos1Connect(t, addr, packets.ConnackSuccess)

	qos1Publish(t, socket, 41, qos1Subject, "storage exhausted")
	qos1Ack(t, socket, 41, packets.PubackQuotaExceeded)
	qos1Publish(t, socket, 42, qos1Subject, "storage recovered")
	qos1Ack(t, socket, 42, packets.PubackSuccess)
	require.EqualValues(t, 2, calls.Load())
}

func TestQoS1RefusesExpiredQueueSample(t *testing.T) {
	_, app := qos1Broker(t, false)
	_, preview := qos1Broker(t, true)
	js := qos1Topology(t, preview, 100, 1)
	target := qos1Target(t, qos1Subject)
	var calls atomic.Int32
	observed := &observedQueueJS{JetStreamContext: js}
	observed.publish = func(*nats.Msg, ...nats.PubOpt) (*nats.PubAck, error) {
		calls.Add(1)
		return &nats.PubAck{Stream: target.Stream, Sequence: 1}, nil
	}
	queue := &qos1Queue{js: observed, generation: qos1Generation, handoffReady: func() bool { return true }}
	srv, addr := qos1Listener(t, app, queue, qos1Auth{Tenant: qos1Tenant, TenantIncarnation: qos1Stamp, Pub: []string{qos1Subject}})
	require.NoError(t, srv.probeRoute(t.Context(), qos1Probe))
	socket := qos1Connect(t, addr, packets.ConnackSuccess)

	sample := queue.sample.Load()
	require.NotNil(t, sample)
	expired := *sample
	expired.validUntil = time.Now().Add(-time.Second)
	queue.sample.Store(&expired)
	if srv.RouteReady() {
		t.Error("an expired queue sample must stop new sessions")
	}
	qos1Publish(t, socket, 1, qos1Subject, "sample expired")
	_, err := packets.ReadPacket(socket)
	require.Zero(t, calls.Load(), "an expired sample must prevent any queue append")
	require.ErrorIs(t, err, io.EOF, "the established device must see no PUBACK")
}

func TestQoS1RequiresLiveHandoffAndTenantStamp(t *testing.T) {
	_, app := qos1Broker(t, false)
	_, preview := qos1Broker(t, true)
	js := qos1Topology(t, preview, 100, 1)
	queue := &qos1Queue{js: js, generation: qos1Generation}
	unready, addr := qos1Listener(t, app, queue, qos1Auth{Tenant: qos1Tenant, TenantIncarnation: qos1Stamp, Pub: []string{qos1Subject}})
	require.NoError(t, unready.probeRoute(t.Context(), qos1Probe))
	qos1Connect(t, addr, packets.ConnackServerUnavailable)

	ready := &qos1Queue{js: js, generation: qos1Generation, handoffReady: func() bool { return true }}
	legacy, addr := qos1Listener(t, app, ready, qos1Auth{Tenant: qos1Tenant, Pub: []string{qos1Subject}})
	require.NoError(t, legacy.probeRoute(t.Context(), qos1Probe))
	// An unstamped grant (a responder or user-management that predates the stamp) still opens
	// a QoS 0 session, and is never offered QoS 1.
	unstamped := qos1ConnectDevice(t, addr, qos1Tenant, "sensor", packets.ConnackSuccess, 0)
	qos1Publish(t, unstamped, 1, qos1Subject, "not offered")
	cp, err := packets.ReadPacket(unstamped)
	if err == nil {
		require.Equal(t, byte(packets.DISCONNECT), cp.Type)
		require.Equal(t, byte(packets.DisconnectQoSNotSupported), cp.Content.(*packets.Disconnect).ReasonCode)
	}

	var handoff atomic.Bool
	handoff.Store(true)
	live := &qos1Queue{js: js, generation: qos1Generation, handoffReady: handoff.Load}
	active, addr := qos1Listener(t, app, live, qos1Auth{Tenant: qos1Tenant, TenantIncarnation: qos1Stamp, Pub: []string{qos1Subject}})
	require.NoError(t, active.probeRoute(t.Context(), qos1Probe))
	socket := qos1Connect(t, addr, packets.ConnackSuccess)
	handoff.Store(false)
	qos1Publish(t, socket, 1, qos1Subject, "no handoff")
	_, err = packets.ReadPacket(socket)
	require.ErrorIs(t, err, io.EOF)
}

func TestQoS1RefreshRefusesQueueDriftAndReplacement(t *testing.T) {
	_, app := qos1Broker(t, false)
	_, preview := qos1Broker(t, true)
	js := qos1Topology(t, preview, 100, 1)
	target := qos1Target(t, qos1Subject)
	limits := messaging.MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 100, Replicas: 1}
	queue := &qos1Queue{js: js, generation: qos1Generation, handoffReady: func() bool { return true }}
	grant := qos1Auth{Tenant: qos1Tenant, TenantIncarnation: qos1Stamp, Pub: []string{qos1Subject}}
	srv, addr := qos1Listener(t, app, queue, grant)
	require.NoError(t, srv.probeRoute(t.Context(), qos1Probe))
	require.True(t, srv.RouteReady())
	cfg := messaging.MQTT5QueueConfig(qos1Instance, qos1Generation, target.Lane, limits)
	require.NoError(t, js.DeleteStream(target.Stream))
	_, err := js.AddStream(cfg)
	require.NoError(t, err)
	require.ErrorContains(t, srv.probeRoute(t.Context(), qos1Probe), "changed identity")
	qos1Connect(t, addr, packets.ConnackServerUnavailable)

	require.NoError(t, js.DeleteStream(target.Stream))
	cfg.Retention = nats.InterestPolicy
	_, err = js.AddStream(cfg)
	require.NoError(t, err)
	fresh := &qos1Queue{js: js, generation: qos1Generation, handoffReady: func() bool { return true }}
	srv, addr = qos1Listener(t, app, fresh, grant)
	require.ErrorContains(t, srv.probeRoute(t.Context(), qos1Probe), "is not a work queue")
	qos1Connect(t, addr, packets.ConnackServerUnavailable)
}

func TestQoS1CannotAppendAcrossTenants(t *testing.T) {
	_, app := qos1Broker(t, false)
	_, preview := qos1Broker(t, true)
	js := qos1Topology(t, preview, 100, 1)
	queue := &qos1Queue{js: js, generation: qos1Generation, handoffReady: func() bool { return true }}
	other := messaging.DeviceEventsSubject(qos1Instance, "other", "sensor")
	srv, addr := qos1Listener(t, app, queue, qos1Auth{Tenant: qos1Tenant, TenantIncarnation: qos1Stamp, Pub: []string{other}})
	require.NoError(t, srv.probeRoute(t.Context(), qos1Probe))
	socket := qos1Connect(t, addr, packets.ConnackSuccess)
	// Both charges must land in ONE accounting window: the counter resets whenever the Unix second
	// advances, and a PUBACK plus a stream round trip separate the two publishes. Pin the window
	// into the future so a second rollover between them cannot make the count read 1.
	srv.mu.Lock()
	srv.tenantBudgets[qos1Tenant].second = time.Now().Add(time.Minute).Unix()
	srv.mu.Unlock()
	qos1Publish(t, socket, 1, other, "wrong tenant")
	qos1Ack(t, socket, 1, packets.PubackNotAuthorized)
	info, err := js.StreamInfo(qos1Target(t, other).Stream)
	require.NoError(t, err)
	require.Zero(t, info.State.Msgs)
	// A topic outside the grant is refused in band too.
	qos1Publish(t, socket, 2, qos1Subject, "not granted")
	qos1Ack(t, socket, 2, packets.PubackNotAuthorized)
	// Both denied PUBLISHes kept the connection open, so both were charged to the tenant's
	// budget: a device cannot spend the listener's work on denied topics for free.
	srv.mu.Lock()
	spent := srv.tenantBudgets[qos1Tenant].publishes
	srv.mu.Unlock()
	require.Equal(t, 2, spent)
}

// The reader waits on a QoS 1 append before it reads the next packet, so a downlink PUBACK
// and a PINGREQ the device sent meanwhile sit unread on the SAME socket. That wait must not
// count against the downlink acknowledgement deadline.
func TestQoS1AppendWaitDoesNotExpireSameSocketDownlinkAck(t *testing.T) {
	_, app := qos1Broker(t, false)
	_, preview := qos1Broker(t, true)
	js := qos1Topology(t, preview, 100, 1)
	atAppend, release := make(chan struct{}), make(chan struct{})
	observed := &observedQueueJS{JetStreamContext: js}
	var started atomic.Bool
	observed.publish = func(msg *nats.Msg, opts ...nats.PubOpt) (*nats.PubAck, error) {
		if started.CompareAndSwap(false, true) {
			close(atAppend)
			select {
			case <-release:
			case <-t.Context().Done():
				return nil, t.Context().Err()
			}
		}
		return js.PublishMsg(msg, opts...)
	}
	var once atomic.Bool
	t.Cleanup(func() {
		if once.CompareAndSwap(false, true) {
			close(release)
		}
	})
	commands := messaging.DeviceScopedSubject(qos1Instance, qos1Tenant, messaging.SubjectDeviceCommands, "sensor")
	queue := &qos1Queue{js: observed, generation: qos1Generation, handoffReady: func() bool { return true }}
	const ackTimeout = 300 * time.Millisecond
	srv, addr := qos1Listener(t, app, queue,
		qos1Auth{Tenant: qos1Tenant, TenantIncarnation: qos1Stamp, Pub: []string{qos1Subject}, Sub: []string{commands}},
		func(s *Server) { s.downlinkAckTimeout = ackTimeout })
	require.NoError(t, srv.probeRoute(t.Context(), qos1Probe))
	socket := qos1Connect(t, addr, packets.ConnackSuccess)

	sub := packets.NewControlPacket(packets.SUBSCRIBE)
	in := sub.Content.(*packets.Subscribe)
	in.PacketID = 1
	in.Subscriptions = []packets.SubOptions{{Topic: SubjectToTopic(commands), QoS: 1}}
	_, err := sub.WriteTo(socket)
	require.NoError(t, err)
	cp, err := packets.ReadPacket(socket)
	require.NoError(t, err)
	require.Equal(t, byte(packets.SUBACK), cp.Type)
	require.NoError(t, app.Publish(commands, []byte("reboot")))
	cp, err = packets.ReadPacket(socket)
	require.NoError(t, err)
	require.Equal(t, byte(packets.PUBLISH), cp.Type)
	down := cp.Content.(*packets.Publish)
	require.Equal(t, byte(1), down.QoS)

	// The uplink stalls in the append; the device acknowledges the downlink at once and pings.
	qos1Publish(t, socket, 7, qos1Subject, "slow")
	select {
	case <-atAppend:
	case <-time.After(3 * time.Second):
		t.Fatal("publish did not reach the Preview queue")
	}
	ack := packets.NewControlPacket(packets.PUBACK)
	ack.Content.(*packets.Puback).PacketID = down.PacketID
	_, err = ack.WriteTo(socket)
	require.NoError(t, err)
	_, err = packets.NewControlPacket(packets.PINGREQ).WriteTo(socket)
	require.NoError(t, err)
	time.Sleep(4 * ackTimeout)
	once.Store(true)
	close(release)

	require.NoError(t, socket.SetReadDeadline(time.Now().Add(5*time.Second)))
	qos1Ack(t, socket, 7, packets.PubackSuccess)
	cp, err = packets.ReadPacket(socket)
	require.NoError(t, err)
	require.Equal(t, byte(packets.PINGRESP), cp.Type)
	require.Zero(t, srv.Stats.DownlinkAckDropped.Load(), "an acknowledgement the reader could not read is not a stalled device")

	// The deadline still holds once the reader is free, even for a device that keeps sending
	// quick QoS 1 uplinks: only real waiting is credited, so an unacknowledged downlink closes.
	require.NoError(t, app.Publish(commands, []byte("again")))
	cp, err = packets.ReadPacket(socket)
	require.NoError(t, err)
	require.Equal(t, byte(packets.PUBLISH), cp.Type)
	sent := time.Now()
	closed := false
	for id := uint16(20); time.Since(sent) < 10*ackTimeout; id++ {
		p := &packets.Publish{QoS: 1, PacketID: id, Topic: SubjectToTopic(qos1Subject), Payload: []byte("tick"),
			Properties: &packets.Properties{}}
		if _, err := p.WriteTo(socket); err != nil {
			closed = true
			break
		}
		if _, err := packets.ReadPacket(socket); err != nil {
			closed = true
			break
		}
		time.Sleep(ackTimeout / 6)
	}
	require.True(t, closed, "quick uplinks must not hold off the downlink deadline")
	require.EqualValues(t, 1, srv.Stats.DownlinkAckDropped.Load())
}
