// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package downlink

import (
	"context"
	"crypto/sha256"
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
	"github.com/devicechain-io/dc-microservice/control"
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
	lost   atomic.Bool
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
	var stale bool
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
		prior := cd.lastNonce(fmt.Sprint(vars["token"]))
		if prior == "" {
			prior = "env-nonce"
		}
		if len(vars) != 2 || vars["dispatchNonce"] == nil || vars["dispatchNonce"] == "" {
			return errors.New("missing current nonce")
		}
		stale = vars["dispatchNonce"] != prior
		field = "confirmCommandDispatch"
	default:
		return errors.New("unexpected CD operation")
	}
	closed := cd.closed.Load() || tenant == "excluded"
	cd.log.add("%s:%s:%s:closed=%t", tenant, field, vars["token"], closed)
	if closed {
		return errors.New("command route excluded")
	}
	if stale {
		return nil // null confirmation
	}
	nonce := cd.rotate(fmt.Sprint(vars["token"]))
	if field == "confirmCommandDispatch" && cd.lost.Load() {
		return errReplyLost
	}
	return json.Unmarshal([]byte(fmt.Sprintf(`{"%s":"%s"}`, field, nonce)), out)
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

func TestSparkplugLostConfirmationSendsNothing(t *testing.T) {
	b := newFenceBroker(t)
	check := b.capture(handoffqual.SparkplugLive, nodeT)
	p := b.pod("leader")
	p.d.fenceClaims = true
	ctx, stop := p.start()
	b.birth(p, false)
	b.cd.lost.Store(true)
	p.liveIn(ctx, "lost", CommandRebirth, "", nil)
	require.NotEmpty(t, b.cd.lastNonce("lost"), "CD committed the rotation")
	b.cd.lost.Store(false)
	p.liveIn(ctx, "lost", CommandRebirth, "", nil)
	stop()
	check()
	require.Equal(t, 1, p.result(ResultClaimFailed))
	require.Equal(t, 1, p.result(ResultClaimLost))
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
	want := []string{"acme:markCommandSent:parked:closed=false"}
	if control.Enforced { // The claim is confirmed again before it is sent.
		want = append(want, "acme:confirmCommandDispatch:parked:closed=false")
	}
	assert.Equal(t, want, b.cd.log.all())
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
	a.d.fenceClaims = true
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

// Pin main's protobuf bytes independently of the encoder, allowing only
// the publish timestamp to vary. CD's SQL counts for these exact mutations
// are pinned by TestExternalHistoryDormantQueryCount.
func TestSparkplugShadowBroker(t *testing.T) {
	for _, fenced := range []bool{false, true} {
		t.Run(fmt.Sprintf("enforcing=%t", fenced), func(t *testing.T) {
			b := newFenceBroker(t)
			wake := b.capture(handoffqual.SparkplugWake, devT)
			live := b.capture(handoffqual.SparkplugLive, nodeT)
			p := b.pod("leader")
			require.Equal(t, control.Enforced, p.d.fenceClaims)
			p.d.fenceClaims = fenced
			p.fetcher.rows = []cmddownlink.DrainCommand{{Token: "wake", Name: CommandWrite, Payload: []byte(writeCmd("Run", true)), Status: "PARKED"}}
			ctx, stop := p.start()
			b.birth(p, false)
			require.Eventually(t, func() bool { return p.result(ResultPublished) == 1 }, confirmWait, 5*time.Millisecond)
			w := b.awaiting("wake")
			waitMQTT(t, b.edge.Publish("spBv1.0/plant-a/DDATA/node-3/pump-1", 1, false, encodeP(t, &sppb.Payload{
				Seq: proto.Uint64(2), Metrics: []*sppb.Payload_Metric{{Alias: proto.Uint64(50), Value: &sppb.Payload_Metric_BooleanValue{BooleanValue: true}}},
			})))
			p.responseTo(t, "wake") // join the DDATA before replacing the table
			ack := p.liveIn(ctx, "live", CommandRebirth, "", nil)
			require.EqualValues(t, 1, ack.acks.Load())
			l := b.awaiting("live")
			waitMQTT(t, b.edge.Publish("spBv1.0/plant-a/NBIRTH/node-3", 1, false, encodeP(t, &sppb.Payload{
				Seq: proto.Uint64(0), Metrics: []*sppb.Payload_Metric{{Name: proto.String("bdSeq"), Value: &sppb.Payload_Metric_LongValue{LongValue: 7}}},
			})))
			for _, record := range []Awaiting{w, l} {
				answer := p.responseTo(t, record.Command)
				assert.True(t, answer.env.Success)
				assert.Empty(t, answer.env.Reach)
				assert.Nil(t, answer.env.Error)
				assert.Equal(t, record.Nonce, answer.env.DispatchNonce)
				assert.Equal(t, record.Wire.SHA256, evidenceOf(t, answer).Wire.SHA256)
			}
			stop()
			want := []string{"acme:markCommandSent:wake:closed=false"}
			if fenced {
				want = append(want, "acme:confirmCommandDispatch:wake:closed=false")
				require.NotEqual(t, "won-wake-1", w.Nonce)
			}
			assert.Equal(t, append(want, "acme:confirmCommandDispatch:live:closed=false"), b.cd.log.all())
			assert.Equal(t, 1, p.log.count("fetch:pump-1"))
			assert.False(t, p.log.has("park:"))
			digest := func(a Awaiting, m *sppb.Payload_Metric) string {
				m.Datatype = proto.Uint32(dtBoolean)
				m.Value = &sppb.Payload_Metric_BooleanValue{BooleanValue: true}
				body, err := proto.Marshal(&sppb.Payload{Timestamp: proto.Uint64(uint64(a.PublishedAt.UnixMilli())), Metrics: []*sppb.Payload_Metric{m}})
				require.NoError(t, err)
				sum := fmt.Sprintf("%x", sha256.Sum256(body))
				assert.Equal(t, sum, a.Wire.SHA256)
				return sum
			}
			wake(digest(w, &sppb.Payload_Metric{Alias: proto.Uint64(50)}))
			live(digest(l, &sppb.Payload_Metric{Name: proto.String("Node Control/Rebirth")}))
		})
	}
}

func TestSparkplugShadowTenantIsolation(t *testing.T) {
	r := newRig(t)
	other := newSource(r.log, "excluded").born("pump-1", devT).declare(devT, "Setpoint", dtInt8)
	cd := &fenceCD{}
	r.d = New(nil, r.responses, r.fetcher, cmddownlink.NewClaimer(cd, "cd"), r.parker, r.store,
		[]Source{r.src, other}, Metrics{Commands: r.commands}, Options{})
	r.d.fenceClaims = true
	body := writeCmd("Setpoint", 5)
	r.fetcher.rows = []cmddownlink.DrainCommand{{Token: "backlog", Name: CommandWrite, Payload: []byte(body), Status: "HELD"}}
	for _, tenant := range []string{"excluded", "acme"} {
		r.d.drain(t.Context(), deviceKey{tenant, "pump-1"})
		r.live(tenant, "pump-1", "live", CommandWrite, body, nil)
	}
	require.Empty(t, other.published())
	require.Len(t, r.src.published(), 2)
	assert.Equal(t, []string{
		"excluded:markCommandSent:backlog:closed=true",
		"excluded:confirmCommandDispatch:live:closed=true",
		"acme:markCommandSent:backlog:closed=false",
		"acme:confirmCommandDispatch:backlog:closed=false",
		"acme:confirmCommandDispatch:live:closed=false",
	}, cd.log.all())
}

func TestSparkplugShadowNeedsRotation(t *testing.T) {
	for _, wake := range []bool{false, true} {
		for _, fault := range []string{"echo", "empty", "missing prior", "lost", "ambiguous"} {
			t.Run(fmt.Sprintf("wake=%t/%s", wake, fault), func(t *testing.T) {
				r := newRig(t)
				r.d.fenceClaims = true
				body := writeCmd("Setpoint", 5)
				w, _ := r.msg("acme", "pump-1", "c", CommandWrite, body, nil)
				switch fault {
				case "echo":
					r.claimer.liveNonce = w.env.DispatchNonce
					if wake {
						r.claimer.liveNonce = r.claimer.drainNonce
					}
				case "empty":
					r.claimer.liveNonce = ""
				case "missing prior":
					w.env.DispatchNonce, r.claimer.drainNonce = "", ""
				case "lost":
					r.claimer.liveNonce, r.claimer.liveWon = "", false
				case "ambiguous":
					r.claimer.liveErr = errReplyLost
				}
				if wake {
					r.fetcher.rows = []cmddownlink.DrainCommand{{Token: "c", Name: CommandWrite, Payload: []byte(body), Status: "PARKED"}}
					r.d.drain(t.Context(), deviceKey{"acme", "pump-1"})
				} else {
					r.d.live(t.Context(), w)
				}
				assert.Empty(t, r.src.published())
				assert.Empty(t, r.responses.all())
				assert.False(t, r.log.has("kvput:"))
				assert.False(t, r.log.has("park:"))
				assert.Equal(t, fault != "missing prior", r.log.has("claim:"))
			})
		}
	}
}

func TestSparkplugShadowTableMoved(t *testing.T) {
	for _, refuse := range []bool{false, true} {
		r := newRig(t)
		r.d.fenceClaims = true
		r.src.moves = 1
		r.src.afterHook = func() {
			r.claimer.liveNonce = "second"
			r.claimer.liveWon = !refuse
			if refuse {
				r.claimer.liveNonce = ""
			}
		}
		r.live("acme", "pump-1", "c", CommandWrite, writeCmd("Setpoint", 5), nil)
		assert.Equal(t, 1, r.log.count("claim:c:claim-nonce"))
		a, ok := r.store.get(AwaitingKey("acme", "c"))
		require.Equal(t, !refuse, ok)
		if refuse {
			require.Empty(t, r.src.published())
			require.Equal(t, 1, r.result(ResultClaimLost))
			continue
		}
		require.Len(t, r.src.published(), 1)
		assert.Equal(t, "second", a.Nonce)
		assert.Equal(t, 2, r.log.count("kvput:"))
		assert.Less(t, r.log.index("kvdel:"), r.log.index("claim:c:claim-nonce"))
	}
}

func TestSparkplugShadowOneAttempt(t *testing.T) {
	r := newRig(t)
	r.d.fenceClaims = true
	j := &job{tenant: "acme", device: "pump-1", token: "c", nonce: "env-nonce", src: r.src, target: devT}
	nonce, won, err := r.d.claimLive(t.Context(), j)
	require.NoError(t, err)
	require.True(t, won)
	require.NotNil(t, j.shadow)
	j.nonce = nonce
	j.shadow.startBy = time.Now().Add(time.Minute)
	var attempts atomic.Int32
	write := func(time.Time) error {
		attempts.Add(1)
		return errReplyLost
	}
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() { _ = j.shadow.Consume(write) })
	}
	wg.Wait()
	require.EqualValues(t, 1, attempts.Load())
}

// A valid rotation is insufficient if the device token moves during the KV
// write. Check that both routes actually pass the permit to the Host.
func TestSparkplugShadowRemappedDuringRecord(t *testing.T) {
	for _, wake := range []bool{false, true} {
		r := newRig(t)
		r.d.fenceClaims = true
		body := writeCmd("Setpoint", 5)
		r.src.afterHook = func() {
			a, ok := r.store.get(AwaitingKey("acme", "c"))
			require.True(t, ok)
			require.Equal(t, "claim-nonce", a.Nonce)
			r.src.born("pump-1", nodeT)
		}
		if wake {
			r.fetcher.rows = []cmddownlink.DrainCommand{{Token: "c", Name: CommandWrite, Payload: []byte(body), Status: "PARKED"}}
			r.d.drain(t.Context(), deviceKey{"acme", "pump-1"})
		} else {
			r.live("acme", "pump-1", "c", CommandWrite, body, nil)
		}
		assert.Empty(t, r.src.published())
		assert.Zero(t, r.store.len())
		assert.Equal(t, 1, r.log.count("park:c:claim-nonce"))
	}
}

// A rebirth asked of a node whose BIRTH moved before the bytes went out is stale: the node has
// already re-birthed. It publishes nothing, leaves no awaiting record, and is not planned again
// on a new confirmation.
func TestSparkplugShadowStaleRebirthIsNotReplanned(t *testing.T) {
	r := newRig(t)
	r.d.fenceClaims = true
	r.src.moves = 1
	r.live("acme", "node-3", "rb", CommandRebirth, ``, nil)
	require.Empty(t, r.src.published())
	_, ok := r.store.get(AwaitingKey("acme", "rb"))
	assert.False(t, ok)
	assert.Equal(t, 1, r.log.count("claim:rb:"), "a stale rebirth took a second confirmation")
	assert.Equal(t, 1, r.result(ResultRefusedMetric))
}
