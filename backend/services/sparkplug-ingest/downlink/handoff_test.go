// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package downlink

import (
	"context"
	"crypto/sha256"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/cmddownlink"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-sparkplug-ingest/host"
)

// Models the CD attempt, including a committed operation whose reply is lost.
// Tests observe each operation and the count of broker publish calls separately.
type dispatchGateFake struct {
	r           *rig
	payload     string
	request     int
	attempt     handoff.Attempt
	state       handoff.AttemptState
	requests    []handoff.ReserveRequest
	settlements []handoff.Settlement
	observation error
	beginHash   handoff.Digest
	beginLost   bool
	settleLost  bool

	result           control.Outcome
	changeAttempt    func(*handoff.Attempt)
	authorize        func(*handoff.Authorization)
	authorizationErr error
	refuseConsume    bool
	onBegin          func()
	statusNonce      string
	changeSettlement func(*handoff.Settlement)
	permit           *dispatchPermitFake
}

var (
	testHolder   = handoff.Producer{Workload: "sparkplug-ingest", BootID: "the-holder"}
	testSendHash = handoff.Digest(sha256.Sum256([]byte("signed send")))
)

var errReplyLost = errors.New("reply lost after commit")

func newDispatchGateFake(r *rig, payload string) *dispatchGateFake {
	gate := &dispatchGateFake{r: r, payload: payload, result: control.OutcomeAdmitted}
	r.d.handoffs = &dispatchHandoffs{client: gate, proofs: gate}
	return gate
}

func (g *dispatchGateFake) reserve(_ context.Context, tenant string, r handoff.ReserveRequest) (handoff.Envelope[handoff.ReserveRequest], error) {
	g.request++
	r.Binding.Activation.Tenant = tenant
	r.Binding.RequestID = strconv.Itoa(g.request)
	if r.Site == handoff.SiteSparkplugWake {
		r.PreviousNonce = "parked-nonce"
	}
	return handoff.Envelope[handoff.ReserveRequest]{Body: r, Certificate: handoff.Certification{Producer: testHolder}}, nil
}

func (g *dispatchGateFake) verifyReservation(_ context.Context, r handoff.Envelope[handoff.Reservation], _ string, payload []byte) error {
	if r.Body.Attempt.PayloadHash != sha256.Sum256(payload) {
		return errors.New("payload mismatch")
	}
	return nil
}

func (g *dispatchGateFake) send(_ context.Context, s handoff.Send) (handoff.Envelope[handoff.Send], handoff.Digest, error) {
	return handoff.Envelope[handoff.Send]{Body: s}, testSendHash, nil
}

func (g *dispatchGateFake) verifyAuthorization(_ context.Context, _ handoff.Envelope[handoff.Authorization], begin handoff.Envelope[handoff.Send]) error {
	if begin.Body.Attempts[0] != g.attempt {
		return errors.New("another begin")
	}
	return g.authorizationErr
}

func (g *dispatchGateFake) settlement(_ context.Context, s handoff.Settlement, err error) (handoff.Envelope[handoff.Settlement], error) {
	g.observation = err
	s.EvidenceHash = sha256.Sum256([]byte("evidence"))
	if g.changeSettlement != nil {
		g.changeSettlement(&s)
	}
	return handoff.Envelope[handoff.Settlement]{Body: s}, nil
}

func (g *dispatchGateFake) lookup(_ context.Context, b handoff.Binding) (handoff.Envelope[handoff.Binding], error) {
	return handoff.Envelope[handoff.Binding]{Body: b}, nil
}

func (g *dispatchGateFake) verifyStatus(context.Context, handoff.Envelope[handoff.Status]) error {
	return nil
}

func (g *dispatchGateFake) ReserveDispatch(_ context.Context, e handoff.Envelope[handoff.ReserveRequest]) (handoff.Envelope[handoff.Reservation], error) {
	r := e.Body
	g.requests = append(g.requests, r)
	g.r.log.add("reserve:%s", r.CommandToken)
	if g.state != "" {
		return handoff.Envelope[handoff.Reservation]{}, errors.New("winning nonce has already moved")
	}
	g.attempt = handoff.Attempt{Request: r, ReservationID: "reservation", WinningNonce: "sparkplug-nonce", Holder: e.Certificate.Producer,
		DeviceToken: "pump-1", PayloadHash: sha256.Sum256([]byte(g.payload))}
	if r.CommandToken == "reboot" {
		g.attempt.DeviceToken = "node-3"
	}
	g.attempt.Admission.Result = g.result
	if g.changeAttempt != nil {
		g.changeAttempt(&g.attempt)
	}
	g.state = handoff.Reserved
	if r.Site == handoff.SiteSparkplugWake {
		g.r.fetcher.remove(r.CommandToken)
	}
	return handoff.Envelope[handoff.Reservation]{Body: handoff.Reservation{Attempt: g.attempt, Remaining: time.Second}}, nil
}

func (g *dispatchGateFake) BeginSend(_ context.Context, e handoff.Envelope[handoff.Send]) (handoff.SendOnce, error) {
	g.r.log.add("begin")
	if g.state != handoff.Reserved || len(e.Body.Attempts) != 1 || e.Body.Attempts[0] != g.attempt {
		return nil, errors.New("begin did not win")
	}
	g.beginHash = e.Body.WireHash
	g.state = handoff.InFlight
	if g.beginLost {
		return nil, errReplyLost
	}
	if g.onBegin != nil {
		g.onBegin()
	}
	answer := handoff.Authorization{SendHash: testSendHash, Holder: testHolder, Remaining: time.Second}
	if g.authorize != nil {
		g.authorize(&answer)
	}
	g.permit = &dispatchPermitFake{answer: answer, refuse: g.refuseConsume}
	return g.permit, nil
}

func (g *dispatchGateFake) SettleDispatch(_ context.Context, e handoff.Envelope[handoff.Settlement]) (handoff.Envelope[handoff.Status], error) {
	s := e.Body
	if !s.Valid() || s.Rejected {
		g.r.log.add("settle:invalid")
		// Sparkplug has no server that refuses a command, so Rejected never applies.
		return handoff.Envelope[handoff.Status]{}, errors.New("not a valid Sparkplug settlement")
	}
	g.settlements = append(g.settlements, s)
	g.r.log.add("settle:%s", s.Outcome)
	g.state = handoff.AttemptState(s.Outcome)
	if g.settleLost {
		return handoff.Envelope[handoff.Status]{}, errReplyLost
	}
	return handoff.Envelope[handoff.Status]{Body: handoff.Status{Attempt: g.attempt, State: g.state, Disposition: dispositionFor(g.state), Nonce: g.statusNonce}}, nil
}

func (g *dispatchGateFake) GetDispatchAttempt(_ context.Context, e handoff.Envelope[handoff.Binding]) (handoff.Envelope[handoff.Status], error) {
	g.r.log.add("lookup:%s", e.Body.RequestID)
	if e.Body != g.attempt.Request.Binding {
		return handoff.Envelope[handoff.Status]{}, errors.New("unknown attempt")
	}
	return handoff.Envelope[handoff.Status]{Body: handoff.Status{Attempt: g.attempt, State: g.state, Disposition: dispositionFor(g.state)}}, nil
}

// dispositionFor is the disposition CD signs beside a state: every status carries one.
func dispositionFor(s handoff.AttemptState) handoff.Disposition {
	if s == handoff.HandedOff {
		return handoff.Disposition{Kind: handoff.Confirmed}
	}
	return handoff.Disposition{Kind: handoff.NoHandoff}
}

type dispatchPermitFake struct {
	answer handoff.Authorization
	refuse bool
	used   bool
}

func (p *dispatchPermitFake) Authorization() handoff.Envelope[handoff.Authorization] {
	return handoff.Envelope[handoff.Authorization]{Body: p.answer}
}

func (p *dispatchPermitFake) Consume(send func(time.Time) error) error {
	if p.used {
		return errors.New("send right already consumed")
	}
	p.used = true
	if p.refuse {
		return errors.New("authorization expired")
	}
	return send(time.Now().Add(time.Second))
}

func TestLiveAndWakeReserveAndAuthorizeRecordedWire(t *testing.T) {
	for _, site := range []handoff.Site{handoff.SiteSparkplugLive, handoff.SiteSparkplugWake} {
		t.Run(string(site), func(t *testing.T) {
			r := newRig(t)
			payload := writeCmd("Setpoint", 5)
			g := newDispatchGateFake(r, payload)
			prevNonce := "env-nonce"
			if site == handoff.SiteSparkplugLive {
				r.live("acme", "pump-1", "cmd", CommandWrite, payload, nil)
			} else {
				prevNonce = "parked-nonce"
				r.fetcher.rows = []cmddownlink.DrainCommand{{Token: "cmd", Name: CommandWrite, Payload: []byte(payload)}}
				r.d.drain(context.Background(), deviceKey{"acme", "pump-1"})
			}
			require.Len(t, g.requests, 1)
			assert.Equal(t, site, g.requests[0].Site)
			assert.Equal(t, prevNonce, g.requests[0].PreviousNonce)
			assert.Equal(t, handoff.Digest(sha256.Sum256([]byte("abc"))), g.beginHash)
			require.Len(t, r.src.published(), 1)
			require.Len(t, g.settlements, 1)
			assert.Equal(t, handoff.ConfirmedHandoff, g.settlements[0].Outcome)
			assert.Equal(t, testSendHash, g.settlements[0].SendHash)
			assert.Zero(t, r.claimer.calls.Load())
			assert.Less(t, r.log.index("kvput:"), r.log.index("begin"))
			assert.Less(t, r.log.index("begin"), r.log.index("publish:"))
			assert.Less(t, r.log.index("publish:"), r.log.index("settle:"))
		})
	}
}

func TestSparkplugReservationPreWireFailuresSettleWithoutBegin(t *testing.T) {
	for _, fault := range []string{"awaiting write", "reboot mark", "session loss", "token remapped", "not born on wake", "term ends", "wake reboot", "table keeps moving"} {
		t.Run(fault, func(t *testing.T) {
			r := newRig(t)
			payload, device, name, token := writeCmd("Setpoint", 5), "pump-1", CommandWrite, "cmd"
			if fault == "reboot mark" || fault == "wake reboot" {
				payload, device, name, token = "", "node-3", CommandReboot, "reboot"
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			switch fault {
			case "awaiting write":
				r.store.putErr = errors.New("KV unavailable")
			case "reboot mark":
				r.store.putRebootErr = errors.New("KV unavailable")
			case "session loss":
				r.src.afterHook = func() { r.src.up = false }
			case "token remapped":
				r.src.afterHook = func() { r.src.index["pump-1"] = nodeT }
			case "not born on wake":
				r.src.notBorn = true
			case "term ends":
				r.src.afterHook = cancel
			case "table keeps moving":
				r.src.moves = 3
			}
			g := newDispatchGateFake(r, payload)
			if fault == "wake reboot" || fault == "not born on wake" {
				r.fetcher.rows = []cmddownlink.DrainCommand{{Token: token, Name: name, Payload: []byte(payload)}}
				r.d.drain(ctx, deviceKey{"acme", device})
			} else {
				w, _ := r.msg("acme", device, token, name, payload, rebootHeaders)
				r.d.live(ctx, w)
			}
			require.Len(t, g.settlements, 1)
			assert.Equal(t, handoff.DefinitiveNoSend, g.settlements[0].Outcome)
			assert.Zero(t, g.settlements[0].SendHash)
			assert.False(t, r.log.has("begin"))
			assert.False(t, r.log.has("park:"))
			assert.Empty(t, r.src.published())
			assert.Zero(t, r.store.len())
			// A refusal is final, so it is answered on the winning nonce. Anything else goes back
			// to the queue through the settlement and is not answered.
			answers := r.responses.of(token)
			if reason, final := map[string]Reason{"wake reboot": ReasonNodeOffline, "reboot mark": ReasonNodeOffline,
				"table keeps moving": ReasonNodeRebirthing}[fault]; final {
				require.Len(t, answers, 1)
				assert.Equal(t, string(reason), reasonOf(answers[0]))
				assert.Equal(t, "sparkplug-nonce", answers[0].env.DispatchNonce)
				assert.Equal(t, cmddownlink.ReachUnsent, answers[0].env.Reach)
			} else {
				assert.Empty(t, answers)
			}
			if fault == "reboot mark" {
				assert.Equal(t, 1, r.result(ResultKVFailed))
			}
		})
	}
}

func TestSparkplugPublishUncertaintyRemainsOutstanding(t *testing.T) {
	r := newRig(t)
	payload := writeCmd("Setpoint", 5)
	g := newDispatchGateFake(r, payload)
	g.settleLost = true
	r.src.publishErr = &host.PublishIndeterminateError{Err: errReplyLost}
	first := r.live("acme", "pump-1", "cmd", CommandWrite, payload, nil)
	assert.EqualValues(t, 1, first.acks.Load(), "the command may be out, so its message must not come back")
	r.live("acme", "pump-1", "cmd", CommandWrite, payload, nil)
	require.Len(t, g.settlements, 1)
	assert.Equal(t, handoff.Indeterminate, g.settlements[0].Outcome)
	assert.Equal(t, handoff.Unknown, g.state)
	assert.True(t, r.log.has("lookup:1"))
	assert.Equal(t, 1, r.log.count("begin"))
	assert.Len(t, r.src.published(), 1)
	assert.Equal(t, 1, r.store.len())
	assert.False(t, r.log.has("park:"))
}

func TestSparkplugLostBeginInspectsOriginalAttemptWithoutPublishing(t *testing.T) {
	r := newRig(t)
	payload := writeCmd("Setpoint", 5)
	g := newDispatchGateFake(r, payload)
	g.beginLost = true
	for range 2 {
		spy := r.live("acme", "pump-1", "cmd", CommandWrite, payload, nil)
		assert.Zero(t, spy.acks.Load())
	}
	assert.True(t, r.log.has("lookup:1"))
	assert.Equal(t, 1, r.log.count("begin"))
	assert.Equal(t, handoff.InFlight, g.state)
	assert.Empty(t, g.settlements)
	assert.Empty(t, r.src.published())
	assert.Zero(t, r.store.len(), "nothing went out, so nothing is awaited")
}

// The holder checks CD's signed answer against its own begin before using it.
func TestSparkplugAuthorizationIsCheckedBeforeUse(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*dispatchGateFake)
	}{
		{"another begin", func(g *dispatchGateFake) { g.authorize = func(a *handoff.Authorization) { a.SendHash[0] ^= 1 } }},
		{"another holder", func(g *dispatchGateFake) { g.authorize = func(a *handoff.Authorization) { a.Holder.BootID = "other" } }},
		{"no time left", func(g *dispatchGateFake) { g.authorize = func(a *handoff.Authorization) { a.Remaining = 0 } }},
		{"bad signature", func(g *dispatchGateFake) { g.authorizationErr = errors.New("bad signature") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRig(t)
			payload := writeCmd("Setpoint", 5)
			g := newDispatchGateFake(r, payload)
			tc.change(g)
			r.live("acme", "pump-1", "cmd", CommandWrite, payload, nil)
			assert.False(t, g.permit.used, "the right must not be used")
			requireGivenBack(t, r, g)
		})
	}
}

// A begin that CD answered is settled with its digest, whatever stopped the
// publish, and the command is left to CD: not answered, not parked.
func TestSparkplugUnusedAuthorizationGivesTheCommandBack(t *testing.T) {
	t.Run("expired before use", func(t *testing.T) {
		r := newRig(t)
		payload := writeCmd("Setpoint", 5)
		g := newDispatchGateFake(r, payload)
		g.refuseConsume = true
		spy := r.live("acme", "pump-1", "cmd", CommandWrite, payload, nil)
		assert.EqualValues(t, 1, spy.acks.Load(), "the envelope's dispatch is spent")
		requireGivenBack(t, r, g)
	})
	t.Run("session lost during begin", func(t *testing.T) {
		r := newRig(t)
		payload := writeCmd("Setpoint", 5)
		g := newDispatchGateFake(r, payload)
		g.onBegin = func() { delete(r.src.index, "pump-1") }
		r.live("acme", "pump-1", "cmd", CommandWrite, payload, nil)
		requireGivenBack(t, r, g)
	})
}

func requireGivenBack(t *testing.T, r *rig, g *dispatchGateFake) {
	t.Helper()
	require.Len(t, g.settlements, 1)
	assert.Equal(t, handoff.DefinitiveNoSend, g.settlements[0].Outcome)
	assert.Equal(t, testSendHash, g.settlements[0].SendHash)
	assert.Empty(t, r.src.published())
	assert.Empty(t, r.responses.of("cmd"))
	assert.Zero(t, r.store.len(), "no record of a command that was not sent")
	assert.Less(t, r.log.index("kvdel:"), r.log.index("settle:"), "the record goes before the row comes back")
	assert.False(t, r.log.has("park:"))
}

func TestSparkplugReservationMustMatch(t *testing.T) {
	for name, change := range map[string]func(*handoff.Attempt){
		"another request":  func(a *handoff.Attempt) { a.Request.CommandToken = "other" },
		"another holder":   func(a *handoff.Attempt) { a.Holder.BootID = "other" },
		"another device":   func(a *handoff.Attempt) { a.DeviceToken = "other" },
		"the nonce it had": func(a *handoff.Attempt) { a.WinningNonce = a.Request.PreviousNonce },
		"no nonce":         func(a *handoff.Attempt) { a.WinningNonce = "" },
		"no reservation":   func(a *handoff.Attempt) { a.ReservationID = "" },
		"no result":        func(a *handoff.Attempt) { a.Admission.Result = "" },
		"a refusal":        func(a *handoff.Attempt) { a.Admission.Result = "SOMETHING_ELSE" },
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			payload := writeCmd("Setpoint", 5)
			g := newDispatchGateFake(r, payload)
			g.changeAttempt = change
			r.live("acme", "pump-1", "cmd", CommandWrite, payload, nil)
			require.Len(t, g.requests, 1)
			assert.False(t, r.log.has("begin"))
			assert.Empty(t, r.src.published())
			assert.Empty(t, g.settlements)
		})
	}
	t.Run("manual over hold", func(t *testing.T) {
		r := newRig(t)
		payload := writeCmd("Setpoint", 5)
		g := newDispatchGateFake(r, payload)
		g.result = control.OutcomeManualOverHold
		r.live("acme", "pump-1", "cmd", CommandWrite, payload, nil)
		assert.Len(t, r.src.published(), 1)
	})
}

// Before a reservation there is nothing to settle, so a command whose target is
// not born is parked for its birth as on the ordinary path.
func TestSparkplugUnbornTargetIsParkedBeforeReservation(t *testing.T) {
	r := newRig(t)
	payload := writeCmd("Setpoint", 5)
	g := newDispatchGateFake(r, payload)
	r.src.notBorn = true
	spy := r.live("acme", "pump-1", "cmd", CommandWrite, payload, nil)
	assert.Empty(t, g.requests)
	assert.True(t, r.log.has("park:"))
	assert.EqualValues(t, 1, spy.acks.Load())
}

// A lost settlement reply does not hold up the rest of the backlog, and a lost
// begin is retried without waiting for a birth that will not come.
func TestSparkplugWakeGoesOnAfterALostSettlement(t *testing.T) {
	r := newRig(t)
	payload := writeCmd("Setpoint", 5)
	g := newDispatchGateFake(r, payload)
	g.settleLost = true
	r.fetcher.rows = []cmddownlink.DrainCommand{{Token: "one", Name: CommandWrite, Payload: []byte(payload)},
		{Token: "two", Name: CommandWrite, Payload: []byte(payload)}}
	r.d.drain(context.Background(), deviceKey{"acme", "pump-1"})
	require.Len(t, g.requests, 2)
}

func TestSparkplugWakeRetriesALostBegin(t *testing.T) {
	r := newRig(t)
	payload := writeCmd("Setpoint", 5)
	g := newDispatchGateFake(r, payload)
	g.beginLost = true
	r.fetcher.rows = []cmddownlink.DrainCommand{{Token: "cmd", Name: CommandWrite, Payload: []byte(payload)}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r.d.drain(ctx, deviceKey{"acme", "pump-1"})
	r.d.mu.Lock()
	defer r.d.mu.Unlock()
	require.Len(t, r.d.timers, 1)
	for timer := range r.d.timers {
		timer.Stop()
	}
}

func TestSparkplugSettlementProofMustMatchTheReport(t *testing.T) {
	for name, change := range map[string]func(*handoff.Settlement){
		"another outcome": func(s *handoff.Settlement) { s.Outcome = handoff.DefinitiveNoSend },
		"no evidence":     func(s *handoff.Settlement) { s.EvidenceHash = handoff.Digest{} },
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			payload := writeCmd("Setpoint", 5)
			g := newDispatchGateFake(r, payload)
			g.changeSettlement = change
			r.live("acme", "pump-1", "cmd", CommandWrite, payload, nil)
			assert.Empty(t, g.settlements)
			assert.False(t, r.log.has("settle:"))
			assert.True(t, r.log.has("lookup:1"))
		})
	}
}

func TestSparkplugSettlementReplyMustNotAnswerAnotherRead(t *testing.T) {
	r := newRig(t)
	payload := writeCmd("Setpoint", 5)
	g := newDispatchGateFake(r, payload)
	g.statusNonce = "a-reconciler-read"
	r.live("acme", "pump-1", "cmd", CommandWrite, payload, nil)
	assert.True(t, r.log.has("lookup:1"), "the reply is inconclusive, so the attempt is inspected")
}
