// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"io"
	"net"
	"net/url"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/cmddownlink"
	"github.com/devicechain-io/dc-microservice/config"
	"github.com/devicechain-io/dc-microservice/core"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/streams"
	dctest "github.com/devicechain-io/dc-microservice/test"
	"github.com/google/uuid"
	"github.com/nats-io/nats.go"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
)

// liveBroker is a real broker behind a proxy that can lose its answers and drop
// the sender's socket. stored counts what the broker itself holds.
type liveBroker struct {
	t      *testing.T
	writer messaging.MessageWriter
	js     nats.JetStreamContext
	stream string
	down   atomic.Bool // refuse new connections
	mute   atomic.Bool // drop the broker's bytes to the sender
	mu     sync.Mutex
	conns  []net.Conn
}

func startLiveBroker(t *testing.T) *liveBroker {
	t.Helper()
	srv := dctest.StartJetStream(t)
	u, err := url.Parse(srv.ClientURL())
	require.NoError(t, err)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	l := &liveBroker{t: t}
	t.Cleanup(func() { _ = ln.Close(); l.cut() })
	go l.accept(ln, u.Host)

	ms := &core.Microservice{InstanceId: "live" + strconv.FormatInt(time.Now().UnixNano(), 10), FunctionalArea: "command-delivery"}
	ms.UseMetricsRegistry(prometheus.NewRegistry())
	ms.InstanceConfiguration.Infrastructure.Nats = config.NatsConfiguration{Hostname: "127.0.0.1", Port: uint32(ln.Addr().(*net.TCPAddr).Port)}
	nmgr := messaging.NewNatsManager(ms, core.NewNoOpLifecycleCallbacks(), nil)
	require.NoError(t, nmgr.Initialize(context.Background()))
	t.Cleanup(func() { _ = nmgr.ExecuteTerminate(context.Background()) })
	w, err := nmgr.NewWriter(streams.DeviceCommands)
	require.NoError(t, err)
	l.writer = w
	l.awaitSocket()

	direct, err := nats.Connect(srv.ClientURL())
	require.NoError(t, err)
	t.Cleanup(direct.Close)
	l.js, err = direct.JetStream()
	require.NoError(t, err)
	l.stream = messaging.StreamName(ms.InstanceId, streams.DeviceCommands)
	return l
}

func (l *liveBroker) accept(ln net.Listener, target string) {
	for {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		b, err := net.Dial("tcp", target)
		if err != nil || l.down.Load() {
			_ = c.Close()
			if b != nil {
				_ = b.Close()
			}
			continue
		}
		l.mu.Lock()
		l.conns = append(l.conns, c, b)
		l.mu.Unlock()
		go func() { _, _ = io.Copy(b, c); _ = b.Close() }()
		go func() { _, _ = io.Copy(answers{c, &l.mute}, b); _ = c.Close() }()
	}
}

type answers struct {
	net.Conn
	mute *atomic.Bool
}

func (a answers) Write(p []byte) (int, error) {
	if a.mute.Load() {
		return len(p), nil
	}
	return a.Conn.Write(p)
}

func (l *liveBroker) cut() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, c := range l.conns {
		_ = c.Close()
	}
	l.conns = nil
}

func (l *liveBroker) answering() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	return messaging.DevicePublishBarrier(l.writer).Clear(ctx)
}

func (l *liveBroker) awaitSocket() {
	l.t.Helper()
	require.Eventually(l.t, l.answering, 20*time.Second, 20*time.Millisecond, "the sender's connection never came up")
}

func (l *liveBroker) stored() uint64 {
	info, err := l.js.StreamInfo(l.stream)
	if err != nil {
		return ^uint64(0)
	}
	return info.State.Msgs
}

// liveSend drives one store, one boot's BrokerProofs and one broker connection.
type liveSend struct {
	*liveBroker
	f       *dispatchFixture
	request h.ReserveRequest
	proofs  *BrokerProofs
	scopes  dispatchScopes
	client  *cmddownlink.ReservationClient
	atWire  func() // runs as the publish is entered
}

// boot starts a sending process over the store: new key, nothing remembered.
func (l *liveSend) boot(outbox cmddownlink.SettlementOutbox) {
	l.t.Helper()
	l.proofs, l.scopes, _, _ = brokerBoot(l.t, l.f, l.request.Binding)
	var err error
	l.client, err = cmddownlink.NewReservationClient(l.f.DispatchStore, l.proofs, outbox)
	require.NoError(l.t, err)
}

func (l *liveSend) reserve() *cmddownlink.ReservedDispatch {
	l.t.Helper()
	r, err := l.client.Reserve(l.f.ctx, l.request)
	require.NoError(l.t, err)
	return r
}

// send publishes as the processor does. The deadline bounds a lost answer.
func (l *liveSend) send(r *cmddownlink.ReservedDispatch) error {
	l.t.Helper()
	ctx, cancel := context.WithTimeout(l.f.ctx, 4*time.Second)
	defer cancel()
	wire, publish, err := l.writer.(messaging.CommandSendWriter).PrepareDeviceSend(ctx, "pump", messaging.Message{Value: []byte("command")})
	require.NoError(l.t, err)
	return r.Send(l.f.ctx, wire, func(startBy time.Time) (h.Outcome, h.Digest, error) {
		if l.atWire != nil {
			l.atWire()
		}
		return publish(startBy)
	})
}

// ends asserts the attempt, its command and the broker's own count together.
func (l *liveSend) ends(a h.Attempt, state h.AttemptState, status CommandStatus, stored uint64) {
	l.t.Helper()
	r, err := storedAttempt(l.f.db, a.Request.Binding)
	require.NoError(l.t, err)
	require.Equal(l.t, state, r.State)
	c := loadOrFail(l.t, l.f.API, l.f.ctx, a.CommandID)
	require.Equal(l.t, status.String(), c.Status)
	require.False(l.t, c.DeliveredTime.Valid, "only the device's answer delivers a command")
	require.Equal(l.t, stored, l.stored(), "messages the broker holds")
}

// again asks for a new send of the same command.
func (l *liveSend) again(a h.Attempt) (*cmddownlink.ReservedDispatch, error) {
	l.request.Binding.RequestID, l.request.PreviousNonce = uuid.NewString(), a.WinningNonce
	return l.client.Reserve(l.f.ctx, l.request)
}

// loseTheAnswer drops the broker's answer, then the socket once the broker has
// the command, and lets the client reconnect while it still waits.
func (l *liveSend) loseTheAnswer() {
	l.mute.Store(true)
	go func() {
		for end := time.Now().Add(3 * time.Second); l.stored() != 1 && time.Now().Before(end); {
			time.Sleep(5 * time.Millisecond)
		}
		l.cut()
		l.mute.Store(false)
	}()
}

var errStalled = errors.New("user-management does not answer")

var liveSends = map[string]func(*testing.T, *liveSend){
	"acknowledged": func(t *testing.T, l *liveSend) {
		r := l.reserve()
		require.NoError(t, l.send(r))
		l.ends(r.Attempt(), h.HandedOff, CommandSent, 1)
		require.Error(t, l.send(r), "the reservation is spent")
		_, err := l.again(r.Attempt())
		require.Error(t, err)
		l.ends(r.Attempt(), h.HandedOff, CommandSent, 1)
	},
	"lost answer and reconnect": func(t *testing.T, l *liveSend) {
		l.atWire = l.loseTheAnswer
		r := l.reserve()
		require.Error(t, l.send(r))
		l.awaitSocket() // whatever the client kept has been written by now
		l.ends(r.Attempt(), h.Unknown, CommandSent, 1)
		_, err := l.again(r.Attempt())
		require.Error(t, err, "an unresolved send blocks the next")
		l.ends(r.Attempt(), h.Unknown, CommandSent, 1)
	},
	"socket lost before the wire": func(t *testing.T, l *liveSend) {
		l.atWire = func() {
			l.down.Store(true)
			l.cut()
			require.Eventually(t, func() bool { return !l.answering() }, 5*time.Second, 5*time.Millisecond)
		}
		r := l.reserve()
		require.Error(t, l.send(r))
		l.ends(r.Attempt(), h.NotSent, CommandQueued, 0)
		l.atWire = nil
		l.down.Store(false)
		l.awaitSocket()
		l.ends(r.Attempt(), h.NotSent, CommandQueued, 0)
		next, err := l.again(r.Attempt())
		require.NoError(t, err)
		require.NoError(t, l.send(next))
		l.ends(next.Attempt(), h.HandedOff, CommandSent, 1)
	},
	"process stopped before it settled": func(t *testing.T, l *liveSend) {
		box := &interruptedBrokerOutbox{}
		l.boot(box)
		r := l.reserve()
		require.ErrorIs(t, l.send(r), context.DeadlineExceeded)
		a := r.Attempt()
		l.ends(a, h.Unknown, CommandSent, 1)
		row, err := storedAttempt(l.f.db, a.Request.Binding)
		require.NoError(t, err)
		l.boot(BrokerSettlementOutbox{Store: l.f.DispatchStore})
		for _, outcome := range []h.Outcome{h.ConfirmedHandoff, h.DefinitiveNoSend} {
			_, err := l.proofs.SignSettlement(l.f.ctx, h.Settlement{Attempt: a, SendHash: h.Digest(row.SendHash), Outcome: outcome, EvidenceHash: h.Digest{1}})
			require.Error(t, err, "another process cannot answer for this one's attempt")
		}
		require.Equal(t, h.ConfirmedHandoff, box.report.Body.Outcome)
		require.Error(t, l.proofs.ProveSettlement(l.f.ctx, box.report, h.Unknown), "nor vouch for a send it did not see")
		_, err = l.again(a)
		require.Error(t, err)
		l.ends(a, h.Unknown, CommandSent, 1)
	},
	"user-management stalls after the publish": func(t *testing.T, l *liveSend) {
		l.atWire = func() {
			l.proofs.Warm = func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
		}
		r := l.reserve()
		require.NoError(t, l.send(r), "the credential in hand is still good")
		l.ends(r.Attempt(), h.HandedOff, CommandSent, 1)
	},
	"credentials evicted after the reserve": func(t *testing.T, l *liveSend) {
		r := l.reserve()
		delete(l.scopes.prepared, h.OpBegin)
		delete(l.scopes.prepared, h.OpAuthorize)
		l.atWire = func() { delete(l.scopes.prepared, h.OpSettle) }
		require.NoError(t, l.send(r))
		l.ends(r.Attempt(), h.HandedOff, CommandSent, 1)
	},
	"evicted and not renewable": func(t *testing.T, l *liveSend) {
		r := l.reserve()
		delete(l.scopes.prepared, h.OpAuthorize)
		l.proofs.Warm = func(context.Context) error { return errStalled }
		require.ErrorIs(t, l.send(r), errStalled)
		l.ends(r.Attempt(), h.NotSent, CommandQueued, 0)
	},
}

func exerciseLiveSend(t *testing.T, f *dispatchFixture, request h.ReserveRequest, run func(*testing.T, *liveSend)) {
	t.Helper()
	l := &liveSend{liveBroker: startLiveBroker(t), f: f, request: request}
	l.boot(BrokerSettlementOutbox{Store: f.DispatchStore})
	run(t, l)
}

// The store, one boot's proofs and a real broker connection together: one
// command, at most one message, and no outcome the connection did not show.
func TestLiveSendOverARealBroker(t *testing.T) {
	for name, run := range liveSends {
		t.Run(name, func(t *testing.T) {
			f := newDispatchFixture(t)
			exerciseLiveSend(t, f, f.request.Body, run)
		})
	}
}
