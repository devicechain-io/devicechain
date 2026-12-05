// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
	dctest "github.com/devicechain-io/dc-microservice/test"
	"github.com/eclipse/paho.golang/packets"
	natsserver "github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/require"
)

// The wire-fault suite: a real broker, real Preview queues, the real listener on a TCP socket, and
// a fault injected between the broker's answer and the listener. Every case is judged twice: by
// what the device saw on the wire, and by what the queue holds.

const (
	faultInstance = "inst-1"
	faultSubject  = "inst-1.acme.devices.sensor.events"
)

type grantFor func(ctx context.Context, clientID string) (*Grant, error)

func (f grantFor) Authorize(ctx context.Context, _ string, _ []byte, clientID string) (*Grant, error) {
	return f(ctx, clientID)
}

func sensorGrant(context.Context, string) (*Grant, error) {
	return &Grant{Tenant: "acme", SuffixLimit: 1, Pub: []string{faultSubject}}, nil
}

type faultWire struct {
	srv  *Server
	nc   *nats.Conn
	js   nats.JetStreamContext // the test's own, unfaulted
	addr string
}

// startFaultWire runs the listener against queues on the given broker URL. A stub handoff
// responder stands in for upgraded event-sources workers and leaves the queues for inspection.
func startFaultWire(t *testing.T, url string, limits messaging.MQTT5QueueLimits, auth Authorizer, tune func(*Config)) *faultWire {
	t.Helper()
	nc, err := nats.Connect(url)
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	js, err := nc.JetStream()
	require.NoError(t, err)
	if _, err := js.KeyValue(messaging.LockBucketName(faultInstance)); err != nil {
		_, err = js.CreateKeyValue(&nats.KeyValueConfig{Bucket: messaging.LockBucketName(faultInstance), TTL: 30 * time.Second})
		require.NoError(t, err)
	}
	require.Eventually(t, func() bool {
		return messaging.EnsureMQTT5Queues(t.Context(), js, faultInstance, limits) == nil
	}, 20*time.Second, 100*time.Millisecond)
	sub, err := messaging.QueueSubscribeSynced(nc, messaging.MQTT5HandoffHealthSubject(faultInstance), "", func(msg *nats.Msg) {
		_ = msg.Respond([]byte(messaging.MQTT5HandoffMode(false)))
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = sub.Unsubscribe() })
	cfg := DefaultConfig()
	cfg.Instance = faultInstance
	if tune != nil {
		tune(&cfg)
	}
	srv, err := New(cfg, nc, auth)
	require.NoError(t, err)
	t.Cleanup(srv.Close)
	control, err := srv.ServeSessionControl()
	require.NoError(t, err)
	t.Cleanup(func() { _ = control.Unsubscribe() })
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() { _ = srv.Serve(ln) }()
	w := &faultWire{srv: srv, nc: nc, js: js, addr: ln.Addr().String()}
	require.Eventually(t, func() bool { return w.check(t.Context()) == nil }, 20*time.Second, 100*time.Millisecond)
	return w
}

func startSingleBroker(t *testing.T) string {
	t.Helper()
	broker, err := natsserver.NewServer(&natsserver.Options{
		Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: dctest.JetStreamStoreDir(t),
	})
	require.NoError(t, err)
	go broker.Start()
	t.Cleanup(broker.Shutdown)
	require.True(t, broker.ReadyForConnections(5*time.Second))
	return broker.ClientURL()
}

func (w *faultWire) check(ctx context.Context) error {
	return w.srv.CheckRoute(ctx, func(context.Context) error { return nil })
}

// dial opens a socket and sends CONNECT. It returns the CONNACK reason, or an error when the
// listener closed the socket without one.
func (w *faultWire) dial(t *testing.T, clientID string) (net.Conn, byte, error) {
	t.Helper()
	conn, err := net.DialTimeout("tcp", w.addr, time.Second)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	require.NoError(t, conn.SetDeadline(time.Now().Add(10*time.Second)))
	packet := packets.NewControlPacket(packets.CONNECT)
	request := packet.Content.(*packets.Connect)
	request.ClientID, request.CleanStart, request.KeepAlive = clientID, true, 30
	_, err = packet.WriteTo(conn)
	require.NoError(t, err)
	reply, err := packets.ReadPacket(conn)
	if err != nil {
		return conn, 0, err
	}
	require.Equal(t, byte(packets.CONNACK), reply.Type)
	return conn, reply.Content.(*packets.Connack).ReasonCode, nil
}

func (w *faultWire) connect(t *testing.T) net.Conn {
	t.Helper()
	conn, code, err := w.dial(t, "inst-1:acme:sensor")
	require.NoError(t, err)
	require.Zero(t, code)
	return conn
}

func sendPublish(t *testing.T, conn net.Conn, pid uint16, payload string) {
	t.Helper()
	packet := packets.NewControlPacket(packets.PUBLISH)
	publish := packet.Content.(*packets.Publish)
	publish.Topic, publish.QoS, publish.PacketID, publish.Payload = strings.ReplaceAll(faultSubject, ".", "/"), 1, pid, []byte(payload)
	_, err := packet.WriteTo(conn)
	require.NoError(t, err)
}

type wireAck struct {
	pid  uint16
	code byte
}

func TestPreviewDoesNotAcknowledgeAnAppendToAReplacementQueue(t *testing.T) {
	limits := messaging.MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 100}
	w := startFaultWire(t, startSingleBroker(t), limits, grantFor(sensorGrant), nil)
	conn := w.connect(t)
	lane := messaging.MQTT5LaneEvents
	stream := messaging.MQTT5QueueStream(faultInstance, lane)
	require.NoError(t, w.js.DeleteStream(stream))
	_, err := w.js.AddStream(messaging.MQTT5QueueConfig(faultInstance, lane, limits))
	require.NoError(t, err)
	// Do not refresh readiness. The established session still holds the old lane binding.
	sendPublish(t, conn, 1, "session from before replacement")
	acks, closed := readAcks(t, conn, 1)
	require.True(t, closed, "ambiguous acceptance must close the socket")
	require.Empty(t, acks, "the device must retain its unacknowledged publish")
	require.Equal(t, []string{"session from before replacement"}, queued(t, w.js), "the replacement really accepted the append")
	_, code, err := w.dial(t, "inst-1:acme:sensor")
	require.NoError(t, err)
	require.Equal(t, byte(packets.ConnackServerUnavailable), code, "a reconnect cannot use an old readiness sample")
	require.NoError(t, w.check(t.Context()))
	_ = w.connect(t)
}

type replicaFault struct {
	nats.JetStreamContext
	underReplicated atomic.Bool
}

func (fault *replicaFault) StreamInfo(stream string, opts ...nats.JSOpt) (*nats.StreamInfo, error) {
	info, err := fault.JetStreamContext.StreamInfo(stream, opts...)
	if err == nil && !fault.underReplicated.Load() {
		info.Config.Replicas = 3
	}
	return info, err
}

func TestPreviewNeverAcknowledgesAnUnderReplicatedAppend(t *testing.T) {
	w := startFaultWire(t, startSingleBroker(t), messaging.MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 100},
		grantFor(sensorGrant), nil)
	fault := &replicaFault{JetStreamContext: w.srv.js}
	w.srv.js = fault
	w.srv.cfg.QueueReplicas = 3
	require.NoError(t, w.check(t.Context()))
	conn := w.connect(t)
	fault.underReplicated.Store(true)
	sendPublish(t, conn, 1, "held only on one replica")
	acks, closed := readAcks(t, conn, 1)
	require.True(t, closed)
	require.Empty(t, acks)
	require.Equal(t, []string{"held only on one replica"}, queued(t, w.js))
	require.Error(t, w.check(t.Context()))
}

func TestPreviewAsyncPublishWindowRefusalIsQuotaExceeded(t *testing.T) {
	w := startFaultWire(t, startSingleBroker(t), messaging.MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 100},
		grantFor(sensorGrant), nil)
	w.srv.js = saturatedPublishWindow{JetStreamContext: w.srv.js}
	conn := w.connect(t)
	sendPublish(t, conn, 1, "refused at the local window")
	acks, closed := readAcks(t, conn, 1)
	require.False(t, closed)
	require.Equal(t, []wireAck{{1, packets.PubackQuotaExceeded}}, acks)
	require.Empty(t, queued(t, w.js))
	stillOpen(t, conn)
}

func TestPreviewStoresTheAuthenticatedTenantIncarnation(t *testing.T) {
	created := time.Unix(1700000000, 123456000).UTC()
	auth := grantFor(func(ctx context.Context, client string) (*Grant, error) {
		grant, err := sensorGrant(ctx, client)
		grant.TenantIncarnation = created
		return grant, err
	})
	w := startFaultWire(t, startSingleBroker(t), messaging.MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 100}, auth, nil)
	conn := w.connect(t)
	sendPublish(t, conn, 1, "registered tenant's payload")
	acks, _ := readAcks(t, conn, 1)
	require.Equal(t, []wireAck{{1, packets.PubackSuccess}}, acks)
	stream := messaging.MQTT5QueueStream(faultInstance, messaging.MQTT5LaneEvents)
	stored, err := w.js.GetMsg(stream, 1)
	require.NoError(t, err)
	require.Equal(t, created.Format(time.RFC3339Nano), stored.Header.Get(messaging.MQTT5HeaderTenantIncarnation))
}

type saturatedPublishWindow struct{ nats.JetStreamContext }

func (saturatedPublishWindow) PublishMsgAsync(*nats.Msg, ...nats.PubOpt) (nats.PubAckFuture, error) {
	return nil, nats.ErrTooManyStalledMsgs
}

// Hold the request itself before it reaches JetStream. Checking for a missing payload after an
// early PUBACK is conclusive because the append still cannot proceed until the test releases it.
type heldAppend struct {
	nats.JetStreamContext
	requested chan struct{}
	release   chan struct{}
	once      sync.Once
}

func (h *heldAppend) PublishMsgAsync(msg *nats.Msg, opts ...nats.PubOpt) (nats.PubAckFuture, error) {
	var hold bool
	h.once.Do(func() { hold = true })
	if !hold {
		return h.JetStreamContext.PublishMsgAsync(msg, opts...)
	}
	out := &resolvedPublish{ok: make(chan *nats.PubAck, 1), err: make(chan error, 1)}
	close(h.requested)
	go func() {
		<-h.release
		ack, err := h.JetStreamContext.PublishMsg(msg, opts...)
		if err != nil {
			out.err <- err
			return
		}
		out.ok <- ack
	}()
	return out, nil
}

func TestPreviewWaitsForJetStreamCommitBeforeSuccess(t *testing.T) {
	w := startFaultWire(t, startSingleBroker(t), messaging.MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 100},
		grantFor(sensorGrant), nil)
	conn, release := holdPreviewAppend(t, w)
	require.Empty(t, queued(t, w.js))
	assertNoEarlyPuback(t, conn)
	release()
	acks, _ := readAcks(t, conn, 1)
	require.Equal(t, []wireAck{{1, packets.PubackSuccess}}, acks)
}

func holdPreviewAppend(t *testing.T, w *faultWire) (net.Conn, func()) {
	t.Helper()
	hold := &heldAppend{JetStreamContext: w.srv.js, requested: make(chan struct{}), release: make(chan struct{})}
	w.srv.js = hold
	release := sync.OnceFunc(func() { close(hold.release) })
	t.Cleanup(release)
	conn := w.connect(t)
	sendPublish(t, conn, 1, "commit barrier")
	select {
	case <-hold.requested:
	case <-time.After(5 * time.Second):
		t.Fatal("listener did not request the append")
	}
	return conn, release
}

func assertNoEarlyPuback(t *testing.T, conn net.Conn) {
	t.Helper()
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(250*time.Millisecond)))
	packet, err := packets.ReadPacket(conn)
	require.Nil(t, packet, "the listener answered before the broker could append")
	var timeout net.Error
	require.ErrorAs(t, err, &timeout)
	require.True(t, timeout.Timeout())
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(10*time.Second)))
}

// readAcks reads PUBACKs until want have arrived or the listener closes the socket.
func readAcks(t *testing.T, conn net.Conn, want int) (acks []wireAck, closed bool) {
	t.Helper()
	for len(acks) < want {
		packet, err := packets.ReadPacket(conn)
		if err != nil {
			require.ErrorIs(t, err, io.EOF, "the listener closes the socket; it must not hang it")
			return acks, true
		}
		require.Equal(t, byte(packets.PUBACK), packet.Type)
		ack := packet.Content.(*packets.Puback)
		acks = append(acks, wireAck{ack.PacketID, ack.ReasonCode})
	}
	return acks, false
}

// stillOpen proves the session survived: a PINGREQ is answered.
func stillOpen(t *testing.T, conn net.Conn) {
	t.Helper()
	_, err := packets.NewControlPacket(packets.PINGREQ).WriteTo(conn)
	require.NoError(t, err)
	packet, err := packets.ReadPacket(conn)
	require.NoError(t, err, "the session must still be open")
	require.Equal(t, byte(packets.PINGRESP), packet.Type)
}

// queued reads every record the events queue holds, in order, without consuming it.
func queued(t *testing.T, js nats.JetStreamContext) []string {
	t.Helper()
	stream := messaging.MQTT5QueueStream(faultInstance, messaging.MQTT5LaneEvents)
	info, err := js.StreamInfo(stream)
	require.NoError(t, err)
	var out []string
	for seq := info.State.FirstSeq; info.State.Msgs > 0 && seq <= info.State.LastSeq; seq++ {
		m, err := js.GetMsg(stream, seq)
		if errors.Is(err, nats.ErrMsgNotFound) {
			continue
		}
		require.NoError(t, err)
		out = append(out, string(m.Data))
	}
	return out
}

// faultJS sends every append to the real broker and then lets fault rewrite the broker's answer
// for the k-th append (0-based) before the listener sees it: the record's fate is the broker's,
// only the reply is lost or forged.
type faultJS struct {
	nats.JetStreamContext
	n     atomic.Int64
	fault func(k int, ack *nats.PubAck, err error) (*nats.PubAck, error)
}

func (f *faultJS) PublishMsgAsync(m *nats.Msg, opts ...nats.PubOpt) (nats.PubAckFuture, error) {
	real, err := f.JetStreamContext.PublishMsgAsync(m, opts...)
	if err != nil {
		return nil, err
	}
	k := int(f.n.Add(1) - 1)
	out := &resolvedPublish{ok: make(chan *nats.PubAck, 1), err: make(chan error, 1)}
	go func() {
		var ack *nats.PubAck
		var err error
		select {
		case ack = <-real.Ok():
		case err = <-real.Err():
		}
		ack, err = f.fault(k, ack, err)
		if err != nil {
			out.err <- err
		} else {
			out.ok <- ack
		}
	}()
	return out, nil
}

// 🔴 A lost, foreign, sequence-less or duplicate PubAck is AMBIGUOUS. The broker stored the
// record, but the listener cannot prove it, so the device gets no PUBACK of any kind for it or
// for anything pipelined behind it. The committed prefix still goes out. A resend after
// reconnecting is acknowledged and the queue then holds that record twice: at-least-once, never
// a false success.
func TestPreviewWireFaultsAreNeverAcknowledged(t *testing.T) {
	queue := messaging.MQTT5QueueStream(faultInstance, messaging.MQTT5LaneEvents)
	for name, rewrite := range map[string]func(*nats.PubAck, error) (*nats.PubAck, error){
		"lost reply after the commit": func(*nats.PubAck, error) (*nats.PubAck, error) { return nil, nats.ErrTimeout },
		"reply naming another stream": func(ack *nats.PubAck, _ error) (*nats.PubAck, error) {
			return &nats.PubAck{Stream: messaging.MqttMessageStore, Sequence: ack.Sequence}, nil
		},
		"reply marked duplicate": func(ack *nats.PubAck, _ error) (*nats.PubAck, error) {
			return &nats.PubAck{Stream: queue, Sequence: ack.Sequence, Duplicate: true}, nil
		},
		"reply with no sequence": func(*nats.PubAck, error) (*nats.PubAck, error) {
			return &nats.PubAck{Stream: queue}, nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := startFaultWire(t, startSingleBroker(t), messaging.MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 100, Replicas: 1}, grantFor(sensorGrant), nil)
			w.srv.js = &faultJS{JetStreamContext: w.srv.js, fault: func(k int, ack *nats.PubAck, err error) (*nats.PubAck, error) {
				if k == 1 && err == nil {
					return rewrite(ack, err)
				}
				return ack, err
			}}
			conn := w.connect(t)
			for pid, payload := range []string{"p1", "p2", "p3"} {
				sendPublish(t, conn, uint16(pid+1), payload)
			}
			acks, closed := readAcks(t, conn, 3)
			require.True(t, closed, "an ambiguous append ends the session")
			require.Equal(t, []wireAck{{1, packets.PubackSuccess}}, acks, "only the committed prefix is acknowledged")
			require.Eventually(t, func() bool { return len(queued(t, w.js)) == 3 }, 5*time.Second, 20*time.Millisecond)
			require.Equal(t, []string{"p1", "p2", "p3"}, queued(t, w.js), "the broker stored what the listener could not confirm")

			// The device resends what it holds unacknowledged, on a new session.
			conn = w.connect(t)
			sendPublish(t, conn, 2, "p2")
			sendPublish(t, conn, 3, "p3")
			acks, closed = readAcks(t, conn, 2)
			require.False(t, closed)
			require.Equal(t, []wireAck{{2, packets.PubackSuccess}, {3, packets.PubackSuccess}}, acks)
			require.Equal(t, []string{"p1", "p2", "p3", "p2", "p3"}, queued(t, w.js),
				"at-least-once: the resent records are held again, beside the copies nobody confirmed")
		})
	}
}

// 🔴 The queue filling in the middle of a pipelined batch is DEFINITE per record: the prefix the
// broker stored is acknowledged, every refused record gets 0x97 in arrival order, and the session
// goes on. Nothing refused is in the queue.
func TestPreviewQueueFullMidBatchAnswersEachRecordInOrder(t *testing.T) {
	w := startFaultWire(t, startSingleBroker(t), messaging.MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 5, Replicas: 1}, grantFor(sensorGrant), nil)
	conn := w.connect(t)
	// Another writer takes two slots after the listener's sample, so the listener believes five
	// are free and the broker refuses the last two of the batch itself.
	target, ok := messaging.MQTT5QueueFor(faultInstance, faultSubject, false)
	require.True(t, ok)
	for _, filler := range []string{"f1", "f2"} {
		_, err := w.js.PublishMsg(&nats.Msg{Subject: target.Subject, Data: []byte(filler)}, nats.ExpectStream(target.Stream))
		require.NoError(t, err)
	}
	for k := range 5 {
		sendPublish(t, conn, uint16(k+1), fmt.Sprintf("b%d", k+1))
	}
	acks, closed := readAcks(t, conn, 5)
	require.False(t, closed, "a full queue is a definite refusal, not a reason to close")
	require.Equal(t, []wireAck{
		{1, packets.PubackSuccess}, {2, packets.PubackSuccess}, {3, packets.PubackSuccess},
		{4, packets.PubackQuotaExceeded}, {5, packets.PubackQuotaExceeded},
	}, acks)
	stillOpen(t, conn)
	require.Equal(t, []string{"f1", "f2", "b1", "b2", "b3"}, queued(t, w.js))
}

// 🔴 r4's CONNECT race: room for the last QoS 1 record disappears AFTER the CONNECT was
// authorized and before the session is registered. The listener must still answer CONNACK 0x88;
// closing the socket without one leaves the device unable to tell a refusal from a network fault.
func TestPreviewConnectLosingTheLastSlotIsAnsweredWithServerUnavailable(t *testing.T) {
	var w *faultWire
	var steal atomic.Bool
	auth := grantFor(func(ctx context.Context, clientID string) (*Grant, error) {
		if steal.Load() {
			// Another session's publish reserves the events queue's only slot while this CONNECT is
			// being authorized.
			sample := w.srv.queues.Load()
			require.NotNil(t, sample)
			require.True(t, w.srv.reserveQueue(sample, messaging.MQTT5LaneEvents, publishOverhead+64))
		}
		return sensorGrant(ctx, clientID)
	})
	w = startFaultWire(t, startSingleBroker(t), messaging.MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 1, Replicas: 1}, auth, nil)
	require.True(t, w.srv.RouteReady())
	steal.Store(true)
	_, code, err := w.dial(t, "inst-1:acme:sensor")
	require.NoError(t, err, "the CONNECT must be answered, not dropped")
	require.Equal(t, byte(0x88), code)
	require.Zero(t, w.srv.Stats.Connects.Load())
}

// Under concurrency every CONNECT on either side of the admission threshold gets a CONNACK: 0 or
// 0x88, never a silent close, while the last slot is taken and returned underneath it.
func TestPreviewConnectsAcrossTheThresholdAreAllAnswered(t *testing.T) {
	w := startFaultWire(t, startSingleBroker(t), messaging.MQTT5QueueLimits{MaxBytes: 1 << 20, MaxMsgs: 1, Replicas: 1},
		grantFor(func(ctx context.Context, clientID string) (*Grant, error) {
			time.Sleep(time.Millisecond) // widen the window between the decision and registration
			return &Grant{Tenant: "acme", SuffixLimit: 32, Pub: []string{faultSubject}}, nil
		}), nil)
	stop := make(chan struct{})
	var toggler sync.WaitGroup
	toggler.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			if sample := w.srv.queues.Load(); sample != nil && w.srv.reserveQueue(sample, messaging.MQTT5LaneEvents, publishOverhead+64) {
				time.Sleep(200 * time.Microsecond)
				w.srv.finishQueueAppend(messaging.MQTT5LaneEvents, publishOverhead+64)
				w.srv.mu.Lock()
				w.srv.storeUsed[messaging.MQTT5LaneEvents] = storeBudget{} // as the next sample would
				w.srv.mu.Unlock()
			}
			time.Sleep(200 * time.Microsecond)
		}
	})
	defer func() { close(stop); toggler.Wait() }()
	var dialers sync.WaitGroup
	codes := make([]byte, 12)
	errs := make([]error, 12)
	for i := range codes {
		dialers.Go(func() {
			_, codes[i], errs[i] = w.dial(t, fmt.Sprintf("inst-1:acme:sensor:s%d", i))
		})
	}
	dialers.Wait()
	for i := range codes {
		require.NoError(t, errs[i], "CONNECT %d closed without a CONNACK", i)
		require.Contains(t, []byte{0, 0x88}, codes[i])
	}
}
