// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package downlink

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
	"github.com/nats-io/nats.go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/devicechain-io/dc-microservice/cmddownlink"
	"github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/test/handoffqual"
	"github.com/devicechain-io/dc-sparkplug-ingest/host"
	sppb "github.com/devicechain-io/dc-sparkplug-ingest/proto"
)

// Use the shipped GraphQL claimer. Pin the v1.18 documents and variables at
// the query boundary. CD owns the fence. Both pods see the same refusal,
// even though the second pod has never observed the first one's claims.
type fenceCD struct {
	log    evlog
	closed atomic.Bool
	mu     sync.Mutex
	seq    int
	issued map[string]string
}

// rotate issues a nonce no earlier grant carried, as the real claimer does,
// so a fixture that kept echoing the last one would fail the awaiting check.
func (cd *fenceCD) rotate(token string) string {
	cd.mu.Lock()
	defer cd.mu.Unlock()
	cd.seq++
	if cd.issued == nil {
		cd.issued = map[string]string{}
	}
	n := fmt.Sprintf("won-%s-%d", token, cd.seq)
	cd.issued[token] = n
	return n
}

func (cd *fenceCD) lastNonce(token string) string {
	cd.mu.Lock()
	defer cd.mu.Unlock()
	return cd.issued[token]
}

func (cd *fenceCD) Query(_ context.Context, _, tenant, query string, vars map[string]any, out any) error {
	var field string
	defer func() {
		if field == "" {
			cd.log.add("unexpected CD request: %s %v", query, vars)
		}
	}()
	switch query {
	case `mutation($token: String!) {
  markCommandSent(token: $token)
}`:
		if len(vars) != 1 {
			return errors.New("unexpected wake variables")
		}
		field = "markCommandSent"
	case `mutation($token: String!, $dispatchNonce: String!) {
  confirmCommandDispatch(token: $token, dispatchNonce: $dispatchNonce)
}`:
		if len(vars) != 2 || vars["dispatchNonce"] != "env-nonce" {
			return errors.New("missing envelope nonce")
		}
		field = "confirmCommandDispatch"
	default:
		return errors.New("unexpected CD operation")
	}
	closed := cd.closed.Load()
	cd.log.add("%s:%s:%s:closed=%t", tenant, field, vars["token"], closed)
	if closed {
		return errors.New("command route excluded")
	}
	return json.Unmarshal([]byte(fmt.Sprintf(`{"%s":"%s"}`, field, cd.rotate(fmt.Sprint(vars["token"])))), out)
}

type fenceBroker struct {
	t     *testing.T
	url   string
	edge  mqtt.Client
	store AwaitingStore
	cd    fenceCD
}

func newFenceBroker(t *testing.T) *fenceBroker {
	t.Helper()
	srv, url := commandBroker(t)
	nc, err := nats.Connect(srv.ClientURL())
	require.NoError(t, err)
	t.Cleanup(nc.Close)
	js, err := nc.JetStream()
	require.NoError(t, err)
	kv, err := js.CreateKeyValue(&nats.KeyValueConfig{Bucket: "awaiting"})
	require.NoError(t, err)
	edge := mqtt.NewClient(mqtt.NewClientOptions().AddBroker(url).SetClientID("edge"))
	waitMQTT(t, edge.Connect())
	t.Cleanup(func() { edge.Disconnect(100) })
	return &fenceBroker{t: t, url: url, edge: edge, store: NewKVAwaitingStore(kv)}
}

func waitMQTT(t *testing.T, tok mqtt.Token) {
	t.Helper()
	require.True(t, tok.WaitTimeout(10*time.Second))
	require.NoError(t, tok.Error())
}

// Finish only after the dispatch checkpoint and the Host's QoS 1 OFFLINE
// on the same connection as its QoS 0 commands. The capture's private marker
// then joins the ordered subscriber. No sleep as evidence of silence.
func (b *fenceBroker) capture(site handoffqual.Site, target host.CommandTarget) func(...string) {
	t := b.t
	t.Helper()
	peer, err := handoffqual.NewPeer(site)
	require.NoError(t, err)
	opts := mqtt.NewClientOptions().AddBroker(b.url).SetClientID("watch-" + target.Node + target.Device)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	sub, err := peer.SubscribeSparkplug(ctx, *opts, target.Topic(), "observe/"+target.String())
	require.NoError(t, err)
	finished := false
	t.Cleanup(func() {
		if !finished {
			sub.Close()
		}
	})
	return func(digests ...string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		window, err := sub.Finish(ctx)
		finished = true
		require.NoError(t, err)
		require.True(t, window.Complete)
		var got []string
		for _, frame := range window.Frames {
			require.Equal(t, target.Topic(), frame.Route)
			got = append(got, hex.EncodeToString(frame.Digest[:]))
		}
		assert.Equal(t, digests, got, "commands delivered on %s", target.Topic())
	}
}

type fencePod struct {
	*rig
	client *host.Client
}

func (b *fenceBroker) pod(id string) *fencePod {
	r := newRig(b.t)
	c := commandHost(b.url, id)
	r.d = New(nil, r.responses, pausedListing{Fetcher: r.fetcher}, cmddownlink.NewClaimer(&b.cd, "cd"),
		r.parker, b.store, []Source{c}, Metrics{Commands: r.commands}, Options{Workers: 1})
	return &fencePod{r, c}
}

func (p *fencePod) start() (context.Context, func()) {
	ctx, stop := p.term(p.t)
	p.client.Connect()
	closePod := sync.OnceFunc(func() { stop(); p.client.Stop() })
	p.t.Cleanup(closePod)
	require.Eventually(p.t, p.client.SessionUp, 15*time.Second, 10*time.Millisecond)
	return ctx, closePod
}

func (b *fenceBroker) birth(p *fencePod, run bool) {
	t := b.t
	t.Helper()
	waitMQTT(t, b.edge.Publish("spBv1.0/plant-a/NBIRTH/node-3", 1, false, encodeP(t, &sppb.Payload{
		Seq: proto.Uint64(0), Metrics: []*sppb.Payload_Metric{
			{Name: proto.String("bdSeq"), Value: &sppb.Payload_Metric_LongValue{LongValue: 7}},
		},
	})))
	waitMQTT(t, b.edge.Publish("spBv1.0/plant-a/DBIRTH/node-3/pump-1", 1, false, encodeP(t, &sppb.Payload{
		Seq: proto.Uint64(1), Metrics: []*sppb.Payload_Metric{
			{Name: proto.String("Run"), Alias: proto.Uint64(50), Datatype: proto.Uint32(dtBoolean), Value: &sppb.Payload_Metric_BooleanValue{BooleanValue: run}},
		},
	})))
	require.Eventually(t, func() bool { return p.client.IndexSize() == 2 }, 10*time.Second, 5*time.Millisecond)
}

func (b *fenceBroker) awaiting(token string) Awaiting {
	stored, err := b.store.List(b.t.Context())
	require.NoError(b.t, err)
	a, ok := stored.Entries[AwaitingKey("acme", token)]
	require.True(b.t, ok)
	require.Equal(b.t, b.cd.lastNonce(token), a.Nonce)
	require.NotEqual(b.t, "won-"+token, a.Nonce)
	return a
}

func TestSparkplugFirstSendRequiresLiveConfirmation(t *testing.T) {
	b := newFenceBroker(t)
	check := b.capture(handoffqual.SparkplugLive, nodeT)
	p := b.pod("leader")
	ctx, stop := p.start()
	b.birth(p, false)
	p.liveIn(ctx, "open", CommandRebirth, "", nil)
	first := b.awaiting("open")
	b.cd.closed.Store(true)
	p.liveIn(ctx, "fenced", CommandRebirth, "", nil)
	stop()
	check(first.Wire.SHA256)
	assert.Equal(t, []string{
		"acme:confirmCommandDispatch:open:closed=false",
		"acme:confirmCommandDispatch:fenced:closed=true",
	}, b.cd.log.all())
	assert.Equal(t, 1, p.result(ResultClaimFailed))
}

// The rig's fakeFetcher has a single backlog. Scope it to the pump so
// NBIRTH doesn't drain the device before its DBIRTH. Optionally stop after
// selection, while the dispatcher still holds an open-route listing.
type pausedListing struct {
	Fetcher
	pause *handoffqual.Pause
	mark  handoffqual.Mark
}

func (f pausedListing) Pending(ctx context.Context, tenant, device string, limit int) ([]cmddownlink.DrainCommand, error) {
	if device != "pump-1" {
		return nil, nil
	}
	rows, err := f.Fetcher.Pending(ctx, tenant, device, limit)
	if err == nil && f.pause != nil {
		err = f.pause.Hit(ctx, f.mark)
	}
	return rows, err
}

func TestSparkplugOpenWakeUsesWinningNonce(t *testing.T) {
	b := newFenceBroker(t)
	check := b.capture(handoffqual.SparkplugWake, devT)
	p := b.pod("leader")
	p.fetcher.rows = []cmddownlink.DrainCommand{{Token: "parked", Name: CommandWrite, Payload: []byte(writeCmd("Run", true)), Status: "PARKED"}}
	_, stop := p.start()
	b.birth(p, false)
	require.Eventually(t, func() bool { return p.result(ResultPublished) == 1 }, 5*time.Second, 5*time.Millisecond)
	stop()
	check(b.awaiting("parked").Wire.SHA256)
	assert.Equal(t, []string{"acme:markCommandSent:parked:closed=false"}, b.cd.log.all())
}

func TestSparkplugBirthWakeRequiresFreshClaim(t *testing.T) {
	b := newFenceBroker(t)
	check := b.capture(handoffqual.SparkplugWake, devT)
	p := b.pod("leader")
	payload := writeCmd("Run", true)
	// A previous winning dispatch was handed back unsent.
	nonce, won, err := p.d.claimer.ClaimDispatch(t.Context(), "acme", "old", "env-nonce")
	require.NoError(t, err)
	require.True(t, won)
	p.fetcher.known = map[string]cmddownlink.DrainCommand{"old": {Token: "old", Name: CommandWrite, Payload: []byte(payload), Status: "PARKED"}}
	parked, err := p.parker.Park(t.Context(), "acme", "old", nonce)
	require.NoError(t, err)
	require.True(t, parked)
	mark := handoffqual.Mark{Site: handoffqual.SparkplugWake, Attempt: "old", Point: handoffqual.BeforeReservation}
	pause, err := handoffqual.Arm(mark)
	require.NoError(t, err)
	p.d.fetcher = pausedListing{p.fetcher, pause, mark}
	_, stop := p.start()
	b.birth(p, false)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	require.NoError(t, pause.Wait(ctx))
	b.cd.closed.Store(true)
	require.NoError(t, pause.Release())
	require.Eventually(t, func() bool { return p.result(ResultClaimFailed)+p.result(ResultPublished) > 0 }, 3*time.Second, 5*time.Millisecond)
	stop()
	check()
	assert.Equal(t, []string{
		"acme:confirmCommandDispatch:old:closed=false",
		"acme:markCommandSent:old:closed=true",
	}, b.cd.log.all())
}

// The real MQTT publish completes, but the caller learns only that the
// result was lost. Its only recovery is a report or timeout, never a resend.
type lostPublish struct{ Source }

func (s lostPublish) PublishMetric(ctx context.Context, ref host.MetricRef, value any, before func(host.CommandWire) error, begin ...host.CommandBegin) (host.CommandWire, error) {
	wire, err := s.Source.PublishMetric(ctx, ref, value, before, begin...)
	if err == nil {
		err = &host.PublishIndeterminateError{Err: errReplyLost}
	}
	return wire, err
}

func TestSparkplugUnknownPublishRepairedAfterFence(t *testing.T) {
	b := newFenceBroker(t)
	check := b.capture(handoffqual.SparkplugLive, devT)
	a := b.pod("original")
	a.d = New(nil, a.responses, a.d.fetcher, a.d.claimer, a.parker, b.store,
		[]Source{lostPublish{a.client}}, Metrics{Commands: a.commands}, Options{Workers: 1})
	ctx, stop := a.start()
	b.birth(a, false)
	payload := writeCmd("Run", true)
	ack := a.liveIn(ctx, "unknown", CommandWrite, payload, nil)
	stop()
	require.Equal(t, 1, a.result(ResultPublishFailed))
	require.EqualValues(t, 1, ack.acks.Load())
	require.False(t, a.log.has("park:"))
	record := b.awaiting("unknown")

	b.cd.closed.Store(true)
	restarted := b.pod("original")
	ctx, stop = restarted.start()
	require.Equal(t, 1, restarted.result(ResultRearmed))
	b.birth(restarted, true)
	res := restarted.responseTo(t, "unknown")
	assert.True(t, res.env.Success)
	assert.Equal(t, record.Nonce, res.env.DispatchNonce)
	// A redelivery after settlement still needs a new confirmation.
	restarted.liveIn(ctx, "unknown", CommandWrite, payload, nil)
	stop()
	check(record.Wire.SHA256)
	assert.Equal(t, []string{
		"acme:confirmCommandDispatch:unknown:closed=false",
		"acme:confirmCommandDispatch:unknown:closed=true",
	}, b.cd.log.all())
}

func TestSparkplugStandbyTakesOverBehindFence(t *testing.T) {
	b := newFenceBroker(t)
	check := b.capture(handoffqual.SparkplugWake, devT)
	a, next := b.pod("leader"), b.pod("standby")
	payload := writeCmd("Run", true)
	next.d.OnBorn("acme", "pump-1", true)
	require.Nil(t, next.d.shardsPtr.Load())
	ctx, stop := a.start()
	b.birth(a, false)
	a.liveIn(ctx, "prior", CommandWrite, payload, nil)
	record := b.awaiting("prior")
	stop()
	b.cd.closed.Store(true)
	next.fetcher.rows = []cmddownlink.DrainCommand{{Token: "parked", Name: CommandWrite, Payload: []byte(payload), Status: "PARKED"}}
	ctx, stop = next.start()
	require.Equal(t, 1, next.result(ResultRearmed))
	b.birth(next, false)
	require.Eventually(t, func() bool { return next.result(ResultClaimFailed)+next.result(ResultPublished) > 0 }, 3*time.Second, 5*time.Millisecond)
	next.liveIn(ctx, "prior", CommandWrite, payload, nil)
	stop()
	check(record.Wire.SHA256)
	assert.Equal(t, []string{
		"acme:confirmCommandDispatch:prior:closed=false",
		"acme:markCommandSent:parked:closed=true",
		"acme:confirmCommandDispatch:prior:closed=true",
	}, b.cd.log.all())
}

// Exercise the guarded path independently of the legacy claim. A reservation
// and its winning nonce predate the closure. Neither authorizes a send if CD
// now refuses BeginSend. Production CD currently refuses adapter reservations
// even earlier, at ReserveDispatch.
type closingStore struct {
	AwaitingStore
	closed *atomic.Bool
}

func (s closingStore) Put(ctx context.Context, key string, a Awaiting) error {
	if err := s.AwaitingStore.Put(ctx, key, a); err != nil {
		return err
	}
	s.closed.Store(true)
	return nil
}

type fencedBegin struct {
	*dispatchGateFake
	closed *atomic.Bool
}

func (g fencedBegin) BeginSend(ctx context.Context, in handoff.Envelope[handoff.Send]) (handoff.SendOnce, error) {
	if g.closed.Load() {
		g.r.log.add("fenced-begin:%s", in.Body.Attempts[0].WinningNonce)
		return nil, errors.New("route closed after reservation")
	}
	return g.dispatchGateFake.BeginSend(ctx, in)
}

func TestSparkplugWakeReservationPredatingFence(t *testing.T) {
	b := newFenceBroker(t)
	check := b.capture(handoffqual.SparkplugWake, devT)
	p := b.pod("leader")
	payload := writeCmd("Run", true)
	gate := newDispatchGateFake(p.rig, payload)
	p.d.handoffs.client = fencedBegin{gate, &b.cd.closed}
	p.d.store = closingStore{b.store, &b.cd.closed}
	p.fetcher.rows = []cmddownlink.DrainCommand{{Token: "reserved", Name: CommandWrite, Payload: []byte(payload), Status: "PARKED"}}
	_, stop := p.start()
	b.birth(p, false)
	require.Eventually(t, func() bool { return p.log.has("lookup:") || p.result(ResultPublished) > 0 }, 3*time.Second, 5*time.Millisecond)
	stop()
	check()
	require.Len(t, gate.requests, 1)
	assert.Equal(t, handoff.SiteSparkplugWake, gate.requests[0].Site)
	assert.Equal(t, "parked-nonce", gate.requests[0].PreviousNonce)
	assert.Equal(t, 1, p.log.count("fenced-begin:sparkplug-nonce"))
	assert.Empty(t, b.cd.log.all(), "fell back to legacy claim")
	stored, err := b.store.List(t.Context())
	require.NoError(t, err)
	assert.Empty(t, stored.Entries, "refused command still armed")
}
