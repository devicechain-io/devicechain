// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package frontend

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/eclipse/paho.golang/packets"
	"github.com/nats-io/jwt/v2"
	"github.com/nats-io/nats-server/v2/server"
	"github.com/nats-io/nats.go"
	"github.com/nats-io/nkeys"
	"github.com/stretchr/testify/require"
)

func TestPreviewLeaseAdmitsOnlyOneReplica(t *testing.T) {
	broker, err := server.NewServer(&server.Options{
		Host: "127.0.0.1", Port: -1, JetStream: true, StoreDir: t.TempDir(),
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
	cfg := DefaultConfig()
	cfg.Instance = "inst-1"
	_, err = js.CreateKeyValue(&nats.KeyValueConfig{Bucket: messaging.LockBucketName(cfg.Instance), TTL: 30 * time.Second})
	require.NoError(t, err)
	newReplica := func() *Server {
		srv, err := New(cfg, nc, &CalloutAuthorizer{})
		require.NoError(t, err)
		t.Cleanup(srv.Close)
		sub, err := srv.ServeSessionControl()
		require.NoError(t, err)
		t.Cleanup(func() { _ = sub.Unsubscribe() })
		return srv
	}
	a, b := newReplica(), newReplica()
	require.NoError(t, a.renewMembership(t.Context()))
	require.Error(t, b.renewMembership(t.Context()))
	require.NoError(t, a.renewMembership(t.Context()))

	lost := &lostOwnerReply{JetStreamContext: a.js, subject: messaging.MQTT5OwnerSubject(cfg.Instance)}
	a.js = lost
	require.ErrorIs(t, a.renewMembership(t.Context()), nats.ErrTimeout)
	require.True(t, lost.committed, "the broker stored the renewal before its reply was lost")
	require.Error(t, b.renewMembership(t.Context()), "the successor must wait out the serving window")
	require.NoError(t, a.renewMembership(t.Context()), "the same owner can recover its latest revision")
	require.Eventually(t, func() bool {
		return b.renewMembership(t.Context()) == nil
	}, 6*time.Second, 50*time.Millisecond, "a successor can recover well before the lock bucket TTL")
	require.Error(t, a.renewMembership(t.Context()), "a replaced owner must never renew the successor's lease")
}

type lostOwnerReply struct {
	nats.JetStreamContext
	subject   string
	committed bool
}

func (j *lostOwnerReply) Publish(subject string, payload []byte, opts ...nats.PubOpt) (*nats.PubAck, error) {
	ack, err := j.JetStreamContext.Publish(subject, payload, opts...)
	if err == nil && subject == j.subject && !j.committed {
		j.committed = true
		return nil, nats.ErrTimeout
	}
	return ack, err
}

func TestSourceBudgetPersistsAfterSocketCloses(t *testing.T) {
	srv := Server{sources: make(map[netip.Addr]sourceBudget)}
	addr := &net.TCPAddr{IP: net.IPv4(10, 0, 0, 1), Port: 12345}
	now := time.Now()
	for range sourceConnectBurst {
		require.True(t, srv.allowSource(addr, now))
	}
	addr.Port++ // new connection, same source
	require.False(t, srv.allowSource(addr, now))
	require.True(t, srv.allowSource(addr, now.Add(sourceRefillInterval)))
}

func TestSuccessfulConnectReturnsCapacityToSharedSource(t *testing.T) {
	srv := Server{sources: make(map[netip.Addr]sourceBudget)}
	addr := &net.TCPAddr{IP: net.IPv4(10, 0, 0, 1), Port: 12345}
	now := time.Now()
	for range 4 * sourceConnectBurst {
		require.True(t, srv.allowSource(addr, now), "devices behind the same NAT can reconnect in sequence")
		srv.refundSource(addr)
	}
}

func TestPreviewGrantsRequireFiniteExpiry(t *testing.T) {
	issuer, err := nkeys.CreateAccount()
	require.NoError(t, err)
	defer issuer.Wipe()
	issuerID, err := issuer.PublicKey()
	require.NoError(t, err)
	user, err := nkeys.CreateUser()
	require.NoError(t, err)
	defer user.Wipe()
	id, err := user.PublicKey()
	require.NoError(t, err)
	claims := jwt.NewUserClaims(id)
	claims.Audience = "APP"
	encode := func() string {
		token, err := claims.Encode(issuer)
		require.NoError(t, err)
		return token
	}
	a := CalloutAuthorizer{Account: "APP", IssuerPublic: issuerID}
	_, err = a.verify(encode(), id)
	require.Error(t, err)
	claims.Expires = time.Now().Add(time.Minute).Unix()
	grant, err := a.verify(encode(), id)
	require.NoError(t, err)
	require.Equal(t, time.Unix(claims.Expires, 0), grant.Expires)
}

func TestPreviewLiveSuffixLimitRejectsRacedAdmission(t *testing.T) {
	const plain = "inst-1:acme:sensor"
	srv := &Server{cfg: Config{Instance: "inst-1"},
		sessions:      map[string]*conn{plain + ":a": {}, plain + "-other:a": {}},
		tenantBudgets: map[string]*tenantBudget{},
	}
	newSocket := func() *conn {
		c := &conn{ctx: t.Context(), grant: &Grant{Tenant: "acme", SuffixLimit: 1}}
		srv.sockets = map[*conn]struct{}{c: {}}
		return c
	}
	require.Equal(t, byte(packets.ConnackQuotaExceeded), srv.register(newSocket(), plain+":b"))
	require.Equal(t, byte(packets.ConnackSuccess), srv.register(newSocket(), plain))
}

func TestPreviewTenantCannotFillTheSharedPublishWindowWithSmallPackets(t *testing.T) {
	srv := &Server{cfg: Config{Instance: "inst-1"}}
	socket := &conn{s: srv, grant: &Grant{Tenant: "acme"}, budget: &tenantBudget{}}
	charge := publishCharge(128)
	for range 64 {
		require.True(t, socket.chargePublish(charge))
	}
	require.False(t, socket.chargePublish(charge))
	socket.releasePublish(charge)
	require.True(t, socket.chargePublish(charge))
}

func TestPreviewDisconnectKeepsOutstandingTenantCharges(t *testing.T) {
	const tenant = "acme"
	budget := &tenantBudget{sockets: 2}
	srv := &Server{cfg: Config{Instance: "inst-1"}, tenantBudgets: map[string]*tenantBudget{tenant: budget}}
	first := &conn{s: srv, grant: &Grant{Tenant: tenant}, clientID: "first", budget: budget}
	second := &conn{s: srv, grant: &Grant{Tenant: tenant}, clientID: "second", budget: budget}
	require.True(t, first.chargePublish(maxTenantPublishBytes))
	srv.unregister(first)
	require.False(t, second.chargePublish(publishCharge(20)), "the first socket's futures can still occupy the replica window")
	first.releasePublish(maxTenantPublishBytes)
	require.True(t, second.chargePublish(publishCharge(20)))
}

func TestPreviewQueueReservationChargesWhatTheSampleMissed(t *testing.T) {
	srv := &Server{}
	events, reports := messaging.MQTT5LaneEvents, messaging.MQTT5LaneReports
	sampleOf := func() *messaging.MQTT5Queues {
		q := &messaging.MQTT5Queues{}
		for _, lane := range messaging.MQTT5Lanes() {
			q.Lanes[lane] = messaging.MQTT5QueueState{Bytes: 100, Messages: 2}
		}
		return q
	}
	before := sampleOf()
	srv.setQueues(before, srv.beginStoreSample())
	require.True(t, srv.reserveQueue(before, events, 50))
	require.False(t, srv.reserveQueue(before, events, 51))
	require.True(t, srv.reserveQueue(before, reports, 100), "lanes are separate queues")
	after := sampleOf()
	sample := srv.beginStoreSample()
	srv.finishQueueAppend(events, 50)
	srv.setQueues(after, sample)
	require.False(t, srv.reserveQueue(before, events, 1), "a reservation is only good against the sample it was checked under")
	require.False(t, srv.reserveQueue(after, events, 51), "a sample may have missed the previous in-flight append")
	require.True(t, srv.reserveQueue(after, events, 49))
	require.False(t, srv.reserveQueue(after, events, 1), "the message cap holds too")
}

func TestPreviewReadinessAccountsForLocallyReservedQueueCapacity(t *testing.T) {
	broker, err := server.NewServer(&server.Options{Host: "127.0.0.1", Port: -1})
	require.NoError(t, err)
	go broker.Start()
	t.Cleanup(broker.Shutdown)
	require.True(t, broker.ReadyForConnections(5*time.Second))
	nc, err := nats.Connect(broker.ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	cfg := DefaultConfig()
	cfg.Instance = "inst-1"
	srv, err := New(cfg, nc, &CalloutAuthorizer{})
	require.NoError(t, err)
	t.Cleanup(srv.Close)
	srv.setServingLease(time.Now().Add(time.Minute))
	srv.routeHealthy.Store(true)
	const shortest = 20
	sample := &messaging.MQTT5Queues{}
	for _, lane := range messaging.MQTT5Lanes() {
		sample.Lanes[lane] = messaging.MQTT5QueueState{Bytes: 1024, Messages: 1, MinPublishLen: shortest}
	}
	srv.setQueues(sample, srv.beginStoreSample())
	require.True(t, srv.RouteReady())
	require.True(t, srv.reserveQueue(sample, messaging.MQTT5LaneResponses, 300))
	require.False(t, srv.RouteReady(), "the responses queue's last slot was reserved after the broker sample")

	srv.finishQueueAppend(messaging.MQTT5LaneResponses, 300)
	tight := &messaging.MQTT5Queues{}
	for _, lane := range messaging.MQTT5Lanes() {
		tight.Lanes[lane] = messaging.MQTT5QueueState{Bytes: publishOverhead + shortest, Messages: 5, MinPublishLen: shortest}
	}
	srv.setQueues(tight, srv.beginStoreSample())
	require.True(t, srv.RouteReady(), "room for exactly the smallest valid publish")
	tight.Lanes[messaging.MQTT5LaneEvents].Bytes--
	require.False(t, srv.RouteReady(), "room for framing and less than the shortest topic admits no valid publish")
}

func TestPreviewFlushesOnlyCommittedPrefixBeforeFailedPublish(t *testing.T) {
	srv := &Server{cfg: DefaultConfig()}
	wire, device := net.Pipe()
	t.Cleanup(func() { _ = device.Close() })
	require.NoError(t, device.SetReadDeadline(time.Now().Add(time.Second)))
	ctx, cancel := context.WithCancel(t.Context())
	socket := &conn{s: srv, nc: wire, bw: bufio.NewWriter(wire), ctx: ctx, cancel: cancel,
		done: make(chan struct{}), maxWire: 1024, acks: make(chan pendingAck, 3)}
	for i := range 3 {
		future := &resolvedPublish{ok: make(chan *nats.PubAck, 1), err: make(chan error, 1)}
		if i == 1 {
			future.err <- nats.ErrTimeout
		} else {
			future.ok <- &nats.PubAck{Stream: testQueue, Sequence: uint64(i + 1)}
		}
		socket.acks <- pendingAck{pid: uint16(i + 1), fut: future, stream: testQueue}
	}
	go socket.ackLoop()
	packet, err := packets.ReadPacket(device)
	require.NoError(t, err)
	ack := packet.Content.(*packets.Puback)
	require.EqualValues(t, 1, ack.PacketID)
	require.Zero(t, ack.ReasonCode)
	_, err = packets.ReadPacket(device)
	require.ErrorIs(t, err, io.EOF)
	require.EqualValues(t, 1, srv.Stats.Acked.Load())
	require.EqualValues(t, 1, srv.Stats.AckFailed.Load())
}

func TestPreviewFlushesCommittedPrefixBeforeWaitingForNextPubAck(t *testing.T) {
	srv := &Server{cfg: DefaultConfig()}
	wire, device := net.Pipe()
	t.Cleanup(func() { _ = device.Close() })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	socket := &conn{s: srv, nc: wire, bw: bufio.NewWriter(wire), ctx: ctx, cancel: cancel,
		done: make(chan struct{}), maxWire: 1024, acks: make(chan pendingAck, 2)}
	var pending *resolvedPublish
	for i := range 2 {
		future := &resolvedPublish{ok: make(chan *nats.PubAck, 1), err: make(chan error, 1)}
		if i == 0 {
			future.ok <- &nats.PubAck{Stream: testQueue, Sequence: uint64(i + 1)}
		}
		pending = future
		socket.acks <- pendingAck{pid: uint16(i + 1), fut: future, stream: testQueue}
	}
	go socket.ackLoop()
	require.NoError(t, device.SetReadDeadline(time.Now().Add(time.Second)))
	packet, err := packets.ReadPacket(device)
	require.NoError(t, err, "the first PUBACK should arrive while the next PubAck is still missing")
	ack := packet.Content.(*packets.Puback)
	require.EqualValues(t, 1, ack.PacketID)
	require.Zero(t, ack.ReasonCode)
	require.NoError(t, device.SetReadDeadline(time.Now().Add(time.Second)))
	pending.err <- nats.ErrTimeout // the publisher's own ack timeout
	_, err = packets.ReadPacket(device)
	require.ErrorIs(t, err, io.EOF)
}

func TestPreviewRetiringSubscriptionPreservesPendingDrop(t *testing.T) {
	broker, err := server.NewServer(&server.Options{Host: "127.0.0.1", Port: -1})
	require.NoError(t, err)
	go broker.Start()
	t.Cleanup(broker.Shutdown)
	require.True(t, broker.ReadyForConnections(5*time.Second))
	nc, err := nats.Connect(broker.ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	srv, err := New(DefaultConfig(), nc, &CalloutAuthorizer{})
	require.NoError(t, err)
	t.Cleanup(srv.Close)
	const subject, topic = "preview.device.request", "preview/device/request"
	for _, action := range []string{"unsubscribe", "replace"} {
		t.Run(action, func(t *testing.T) {
			wire, device := net.Pipe()
			t.Cleanup(func() { _ = device.Close() })
			go func() { _, _ = io.Copy(io.Discard, device) }()
			ctx, cancel := context.WithCancel(t.Context())
			socket := &conn{s: srv, nc: wire, bw: bufio.NewWriter(wire), ctx: ctx, cancel: cancel,
				grant: &Grant{Sub: []string{subject}}, done: make(chan struct{}), maxWire: 1024, subs: map[string]*nats.Subscription{}}
			t.Cleanup(socket.close)
			option := packets.SubOptions{Topic: topic, QoS: 1}
			require.Equal(t, byte(1), socket.subscribe(option, nil))
			require.NoError(t, nc.FlushTimeout(time.Second))
			dropped := make(chan error, 1)
			nc.SetErrorHandler(func(_ *nats.Conn, _ *nats.Subscription, err error) { dropped <- err })
			require.NoError(t, nc.Publish(subject, make([]byte, 192<<10)))
			select {
			case err := <-dropped:
				require.ErrorIs(t, err, nats.ErrSlowConsumer)
			case <-time.After(time.Second):
				t.Fatal("NATS did not drop the delivery")
			}

			// No periodic watchdog is running. A pending drop must survive removal
			// even if the next check of the active subscriptions never runs.
			if action == "unsubscribe" {
				socket.onUnsubscribe(&packets.Unsubscribe{PacketID: 1, Topics: []string{topic}})
			} else {
				socket.subscribe(option, nil)
			}
			select {
			case <-socket.done:
			case <-time.After(time.Second):
				t.Fatal("retiring the subscription hid the downlink drop")
			}
		})
	}
}

// 🔴 A success PUBACK only for the queue's own record of this append. Every other answer is
// AMBIGUOUS — the record may be stored somewhere, or nowhere — so the session closes with no PUBACK
// for it, while a committed prefix still goes out.
func TestPreviewNeverAcknowledgesAnAnswerThatIsNotTheQueuesOwn(t *testing.T) {
	queue := messaging.MQTT5QueueStream("inst-1", messaging.MQTT5LaneEvents)
	for name, outcome := range map[string]func(*resolvedPublish){
		"another stream": func(f *resolvedPublish) { f.ok <- &nats.PubAck{Stream: messaging.MqttMessageStore, Sequence: 17} },
		"no sequence":    func(f *resolvedPublish) { f.ok <- &nats.PubAck{Stream: queue} },
		"duplicate":      func(f *resolvedPublish) { f.ok <- &nats.PubAck{Stream: queue, Sequence: 17, Duplicate: true} },
		"lost reply":     func(f *resolvedPublish) { f.err <- nats.ErrTimeout },
		"no responders":  func(f *resolvedPublish) { f.err <- nats.ErrNoResponders },
		"wrong stream API": func(f *resolvedPublish) {
			f.err <- &nats.APIError{Code: 400, ErrorCode: 10060, Description: "expected stream does not match"}
		},
	} {
		t.Run(name, func(t *testing.T) {
			srv := &Server{cfg: Config{AckTimeout: 20 * time.Millisecond, WriteTimeout: time.Second}}
			socket, device := pipeSocket(t, srv, 2)
			first := &resolvedPublish{ok: make(chan *nats.PubAck, 1), err: make(chan error, 1)}
			first.ok <- &nats.PubAck{Stream: queue, Sequence: 16}
			socket.acks <- pendingAck{pid: 1, fut: first, stream: queue}
			second := &resolvedPublish{ok: make(chan *nats.PubAck, 1), err: make(chan error, 1)}
			outcome(second)
			socket.acks <- pendingAck{pid: 2, fut: second, stream: queue}
			go socket.ackLoop()
			packet, err := packets.ReadPacket(device)
			require.NoError(t, err)
			require.EqualValues(t, 1, packet.Content.(*packets.Puback).PacketID)
			require.Zero(t, packet.Content.(*packets.Puback).ReasonCode)
			_, err = packets.ReadPacket(device)
			require.ErrorIs(t, err, io.EOF, "no PUBACK of any kind for an ambiguous append")
			require.EqualValues(t, 1, srv.Stats.Acked.Load())
			require.EqualValues(t, 1, srv.Stats.AckFailed.Load())
		})
	}
}

// 🔴 A DEFINITE refusal is answered in-band with its MQTT 5 reason code and the session goes on:
// the queue's own "full" (discard-new at a cap, or out of storage), and the listener's refusal
// before any append. The next publish is answered on its own merits.
func TestPreviewAnswersADefiniteRefusalInBandAndKeepsTheSession(t *testing.T) {
	queue := messaging.MQTT5QueueStream("inst-1", messaging.MQTT5LaneReports)
	refused := func(err error) pendingAck {
		f := &resolvedPublish{ok: make(chan *nats.PubAck, 1), err: make(chan error, 1)}
		f.err <- err
		return pendingAck{pid: 1, fut: f, stream: queue}
	}
	for name, refusal := range map[string]pendingAck{
		"queue at its message cap":  refused(&nats.APIError{Code: 503, ErrorCode: 10077, Description: "maximum messages exceeded"}),
		"queue at its byte cap":     refused(&nats.APIError{Code: 503, ErrorCode: 10077, Description: "maximum bytes exceeded"}),
		"broker storage exhausted":  refused(&nats.APIError{Code: 503, ErrorCode: 10047, Description: "insufficient storage resources available"}),
		"refused before any append": {pid: 1, code: packets.PubackQuotaExceeded},
	} {
		t.Run(name, func(t *testing.T) {
			srv := &Server{cfg: Config{AckTimeout: 20 * time.Millisecond, WriteTimeout: time.Second}}
			socket, device := pipeSocket(t, srv, 2)
			socket.acks <- refusal
			next := &resolvedPublish{ok: make(chan *nats.PubAck, 1), err: make(chan error, 1)}
			next.ok <- &nats.PubAck{Stream: queue, Sequence: 9}
			socket.acks <- pendingAck{pid: 2, fut: next, stream: queue}
			go socket.ackLoop()
			for _, want := range []struct {
				pid  uint16
				code byte
			}{{1, packets.PubackQuotaExceeded}, {2, packets.PubackSuccess}} {
				packet, err := packets.ReadPacket(device)
				require.NoError(t, err, "the session survives a definite refusal")
				ack := packet.Content.(*packets.Puback)
				require.Equal(t, want.pid, ack.PacketID, "PUBACKs go out in arrival order")
				require.Equal(t, want.code, ack.ReasonCode)
			}
			require.Eventually(t, func() bool { return srv.Stats.Acked.Load() == 1 }, time.Second, 5*time.Millisecond)
		})
	}
}

func pipeSocket(t *testing.T, srv *Server, depth int) (*conn, net.Conn) {
	t.Helper()
	wire, device := net.Pipe()
	t.Cleanup(func() { _ = device.Close() })
	require.NoError(t, device.SetReadDeadline(time.Now().Add(2*time.Second)))
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	return &conn{s: srv, nc: wire, bw: bufio.NewWriter(wire), ctx: ctx, cancel: cancel,
		done: make(chan struct{}), maxWire: 1024, acks: make(chan pendingAck, depth)}, device
}

var testQueue = messaging.MQTT5QueueStream("inst-1", messaging.MQTT5LaneEvents)

type resolvedPublish struct {
	nats.PubAckFuture
	ok  chan *nats.PubAck
	err chan error
}

func (f *resolvedPublish) Ok() <-chan *nats.PubAck { return f.ok }

func (f *resolvedPublish) Err() <-chan error { return f.err }
