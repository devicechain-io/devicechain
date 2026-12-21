// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package lpwan

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/cmddownlink"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/egress"
	"github.com/devicechain-io/dc-microservice/handoff"

	"github.com/devicechain-io/dc-outbound-connectors/connectorspec"
)

// reservationFixture exercises the protocol boundary without a deployed gate
// or signer. A repeated reservation can return the original attempt, but
// once begun, that attempt can never acquire a second send authorization.
type reservationFixture struct {
	t              *testing.T
	r              *rig
	attempt        handoff.Attempt
	state          handoff.AttemptState
	transportCalls atomic.Int32
	consumed       atomic.Bool
	reserves       int
	begins         int
	lookups        int
	sendHash       handoff.Digest
	begin          handoff.Send
	settlements    []handoff.Settlement
	onReserve      func()
	onBegin        func()
	onSettle       func()
	startBudget    time.Duration
	denyBegin      bool
	loseBeginAck   bool
	loseSettleAck  bool
	refuseConsume  bool
	consumes       int
	verifyErr      error
	verified       handoff.Send
	callTwice      bool
	result         control.Outcome
	late           func(time.Time) error
	// Alter what CD answers, not what it holds.
	alterReserved func(*handoff.Attempt)
	alterSettled  func(*handoff.Attempt)
	alterAnswer   func(*handoff.Authorization)
	statusNonce   string
}

func guardedRig(t *testing.T, r *rig, serve http.HandlerFunc) (*reservationFixture, string) {
	t.Helper()
	f := &reservationFixture{t: t, r: r, result: control.OutcomeAdmitted, startBudget: 4 * time.Second, sendHash: sha256.Sum256([]byte("signed test begin"))}
	r.a.reservations = &reservationDispatch{client: f, proofs: f}
	r.a.sender = Router{ChirpStack: NewChirpStackWithTransport(http.DefaultTransport),
		TTS: NewTTSWithTransport(http.DefaultTransport), Webhook: NewWebhookWithTransport(http.DefaultTransport)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		f.transportCalls.Add(1)
		if !f.consumed.Load() {
			t.Error("network server received a request before BeginSend authorization was consumed")
		}
		serve(w, req)
	}))
	t.Cleanup(srv.Close)
	r.links.target = target(t, srv.URL)
	return f, srv.URL
}

func (f *reservationFixture) Reserve(_ context.Context, req handoff.ReserveRequest) (handoff.Envelope[handoff.ReserveRequest], error) {
	req.Binding.RequestID = "test-request"
	req.Binding.Activation.Epoch = 1
	req.Binding.Activation.Revision = 1
	req.Binding.Incarnation = 1
	return handoff.Envelope[handoff.ReserveRequest]{
		Body: req, Certificate: handoff.Certification{Producer: handoff.Producer{BootID: "test-boot"}},
	}, nil
}

func (f *reservationFixture) Begin(_ context.Context, send handoff.Send) (handoff.Envelope[handoff.Send], handoff.Digest, error) {
	return handoff.Envelope[handoff.Send]{Body: send}, f.sendHash, nil
}

func (f *reservationFixture) VerifyAuthorization(_ context.Context, answer handoff.Envelope[handoff.Authorization], begin handoff.Envelope[handoff.Send]) error {
	require.Zero(f.t, f.consumes, "the authorization is checked before it is consumed")
	require.Equal(f.t, "test signature", answer.Signature)
	f.verified = begin.Body
	return f.verifyErr
}

func (f *reservationFixture) Authorization() handoff.Envelope[handoff.Authorization] {
	answer := handoff.Envelope[handoff.Authorization]{Signature: "test signature",
		Body: handoff.Authorization{SendHash: f.sendHash, Holder: f.attempt.Holder, Remaining: 4 * time.Second}}
	if f.alterAnswer != nil {
		f.alterAnswer(&answer.Body)
	}
	return answer
}

func (f *reservationFixture) Settle(_ context.Context, s handoff.Settlement) (handoff.Envelope[handoff.Settlement], error) {
	return handoff.Envelope[handoff.Settlement]{Body: s}, nil
}

func (f *reservationFixture) Lookup(_ context.Context, b handoff.Binding) (handoff.Envelope[handoff.Binding], error) {
	return handoff.Envelope[handoff.Binding]{Body: b}, nil
}

func (f *reservationFixture) ReserveDispatch(_ context.Context, env handoff.Envelope[handoff.ReserveRequest]) (handoff.Envelope[handoff.Reservation], error) {
	f.reserves++
	if f.state == "" {
		f.attempt = handoff.Attempt{Request: env.Body, Holder: env.Certificate.Producer,
			ReservationID: "test-reservation", DeviceToken: "dev-1", WinningNonce: "reserved-nonce",
			Admission: handoff.Admission{Result: f.result}, StartBefore: f.r.now.Add(5 * time.Second)}
		f.state = handoff.Reserved
	}
	if f.onReserve != nil {
		f.onReserve()
	}
	answer := f.attempt
	if f.alterReserved != nil {
		f.alterReserved(&answer)
	}
	return handoff.Envelope[handoff.Reservation]{Body: handoff.Reservation{Attempt: answer, Remaining: 5 * time.Second}}, nil
}

func (f *reservationFixture) BeginSend(_ context.Context, env handoff.Envelope[handoff.Send]) (handoff.SendOnce, error) {
	f.begins++
	require.Equal(f.t, []handoff.Attempt{f.attempt}, env.Body.Attempts)
	require.NotEmpty(f.t, env.Body.WireHash)
	f.begin = env.Body
	if f.denyBegin || f.state != handoff.Reserved {
		return nil, errors.New("gate sealed or attempt already begun")
	}
	f.state = handoff.InFlight
	if f.loseBeginAck {
		return nil, errors.New("begin response lost")
	}
	if f.onBegin != nil {
		f.onBegin()
	}
	return f, nil
}

func (f *reservationFixture) Consume(send func(time.Time) error) error {
	f.consumes++
	require.Equal(f.t, f.begin, f.verified, "the authorization is verified against the begin that was signed")
	if f.consumed.Swap(true) {
		return errors.New("already consumed")
	}
	if f.refuseConsume {
		f.late = send
		return errors.New("authorization expired")
	}
	err := send(f.r.now.Add(f.startBudget))
	if f.callTwice {
		require.Error(f.t, send(f.r.now.Add(f.startBudget)))
	}
	return err
}

func (f *reservationFixture) SettleDispatch(_ context.Context, env handoff.Envelope[handoff.Settlement]) (handoff.Envelope[handoff.Status], error) {
	if f.onSettle != nil {
		f.onSettle()
	}
	f.settlements = append(f.settlements, env.Body)
	require.Equal(f.t, f.attempt, env.Body.Attempt)
	require.True(f.t, env.Body.Valid())
	if f.state == handoff.InFlight {
		require.Equal(f.t, f.sendHash, env.Body.SendHash)
	} else {
		require.Equal(f.t, handoff.Reserved, f.state)
		require.Equal(f.t, handoff.DefinitiveNoSend, env.Body.Outcome)
		require.Empty(f.t, env.Body.SendHash)
	}
	f.state = handoff.AttemptState(env.Body.Outcome)
	if f.loseSettleAck {
		return handoff.Envelope[handoff.Status]{}, errors.New("settlement response lost")
	}
	reply := f.status()
	if f.alterSettled != nil {
		f.alterSettled(&reply.Body.Attempt)
	}
	return reply, nil
}

func (f *reservationFixture) GetDispatchAttempt(_ context.Context, env handoff.Envelope[handoff.Binding]) (handoff.Envelope[handoff.Status], error) {
	f.lookups++
	require.Equal(f.t, f.attempt.Request.Binding, env.Body)
	return f.status(), nil
}

func (f *reservationFixture) status() handoff.Envelope[handoff.Status] {
	return handoff.Envelope[handoff.Status]{Body: handoff.Status{Attempt: f.attempt, State: f.state, Disposition: dispositionFor(f.state), Nonce: f.statusNonce}}
}

// dispositionFor is the disposition CD signs beside a state: every status carries one.
func dispositionFor(s handoff.AttemptState) handoff.Disposition {
	if s == handoff.HandedOff {
		return handoff.Disposition{Kind: handoff.Confirmed}
	}
	return handoff.Disposition{Kind: handoff.NoHandoff}
}

func TestReservedEnqueueSettlesBeforeWaitingForDeviceAck(t *testing.T) {
	for _, variant := range []struct {
		name string
		link func(*testing.T, string) connectorspec.LoRaWANDownlinkTarget
	}{
		{"ChirpStack", target}, {"The Things Stack", ttsTarget},
		{"webhook", func(t *testing.T, base string) connectorspec.LoRaWANDownlinkTarget {
			return webhookTarget(t, base, true)
		}},
	} {
		t.Run(variant.name, func(t *testing.T) {
			r, pending := newConfirmedRig(t)
			type observedRequest struct {
				body       []byte
				protoMajor int
				close      bool
			}
			wire := make(chan observedRequest, 2)
			f, base := guardedRig(t, r, func(w http.ResponseWriter, req *http.Request) {
				body, _ := io.ReadAll(req.Body)
				wire <- observedRequest{body: body, protoMajor: req.ProtoMajor, close: req.Close}
				_, _ = io.WriteString(w, `{"id":"queue-id"}`)
			})
			r.devices.ttsID = "dev-1"
			r.links.target = variant.link(t, base)
			f.onSettle = func() {
				require.Zero(t, pending.size(), "device ACK tracking starts after CD records the enqueue")
				require.Empty(t, r.resp.envs)
			}
			require.True(t, r.handle(t, subject, envelope(t, confirmedParams), routed()).acked)
			require.Equal(t, int32(1), f.transportCalls.Load())
			got := <-wire
			require.NotEmpty(t, got.body)
			require.Equal(t, 1, got.protoMajor)
			require.True(t, got.close)
			require.Equal(t, handoff.LPWAN, f.attempt.Request.Transport)
			require.Equal(t, handoff.SiteLPWAN, f.attempt.Request.Site)
			require.Equal(t, "env-nonce", f.attempt.Request.PreviousNonce)
			require.Zero(t, r.claim.calls)
			require.Equal(t, handoff.HandedOff, f.state)
			require.Len(t, f.settlements, 1)
			require.Empty(t, r.resp.envs, "enqueue acceptance is independent of the device ACK")
			require.Equal(t, 1, pending.size())
			for _, row := range pending.rows {
				require.Equal(t, f.attempt.WinningNonce, row.DispatchNonce)
				require.NotEmpty(t, row.QueueItemID)
			}
		})
	}
}

// The start deadline bounds the start only: an enqueue that had its connection
// in time is answered even when the network server replies after the deadline.
func TestReservationStartBudgetDoesNotCancelStartedEnqueue(t *testing.T) {
	r := newRig(t, nil)
	const budget = 200 * time.Millisecond
	f, _ := guardedRig(t, r, func(w http.ResponseWriter, _ *http.Request) {
		<-time.After(2 * budget) // the answer arrives after the start deadline
		_, _ = io.WriteString(w, `{"id":"queue-id"}`)
	})
	f.startBudget = budget
	require.True(t, r.handle(t, subject, envelope(t, goodParams), routed()).acked)
	require.Equal(t, int32(1), f.transportCalls.Load())
	require.Equal(t, handoff.HandedOff, f.state)
}

func TestReservedEnqueueClassifiesNetworkOutcome(t *testing.T) {
	for _, c := range []struct {
		name    string
		serve   http.HandlerFunc
		blocked bool
		state   handoff.AttemptState
		reach   string
	}{
		{"connection lost after enqueue", func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }, false,
			handoff.Unknown, cmddownlink.ReachUnanswered},
		{"success missing queue ID", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{}`) }, false,
			handoff.Unknown, cmddownlink.ReachUnanswered},
		{"documented rejection", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadRequest) }, false,
			handoff.NotSent, cmddownlink.ReachUnsent},
		{"egress refusal", func(http.ResponseWriter, *http.Request) {}, true,
			handoff.NotSent, cmddownlink.ReachUnsent},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t, nil)
			f, _ := guardedRig(t, r, c.serve)
			if c.blocked {
				r.a.sender = Router{ChirpStack: NewChirpStack(nil)}
			}
			require.True(t, r.handle(t, subject, envelope(t, goodParams), routed()).acked)
			require.Equal(t, c.state, f.state)
			require.Len(t, f.settlements, 1)
			require.Equal(t, c.name == "documented rejection", f.settlements[0].Rejected)
			require.Len(t, r.resp.envs, 1)
			require.Equal(t, c.reach, r.resp.envs[0].Reach)
			require.Equal(t, f.attempt.WinningNonce, r.resp.envs[0].DispatchNonce)
			if c.blocked {
				require.Zero(t, f.transportCalls.Load())
			} else {
				require.Equal(t, int32(1), f.transportCalls.Load())
			}
		})
	}
}

func TestReservedEnqueueRequiresFreshBegin(t *testing.T) {
	for _, lost := range []bool{false, true} {
		r := newRig(t, nil)
		f, _ := guardedRig(t, r, func(http.ResponseWriter, *http.Request) {})
		f.denyBegin, f.loseBeginAck = !lost, lost
		for range 2 {
			require.False(t, r.handle(t, subject, envelope(t, goodParams), routed()).acked)
		}
		require.Equal(t, 2, f.begins)
		require.Equal(t, 2, f.lookups)
		require.Zero(t, f.transportCalls.Load())
		require.Empty(t, f.settlements)
		require.Empty(t, r.resp.envs)
		require.Zero(t, r.claim.calls)
	}
}

func TestReservedEnqueueDoesNotRepeatAfterLostAcknowledgements(t *testing.T) {
	r, pending := newConfirmedRig(t)
	f, _ := guardedRig(t, r, func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) })
	f.loseSettleAck = true
	for range 2 {
		require.False(t, r.handle(t, subject, envelope(t, confirmedParams), routed()).acked)
	}
	require.Equal(t, 2, f.reserves)
	require.Equal(t, 2, f.lookups)
	require.Equal(t, handoff.Unknown, f.state)
	require.Len(t, f.settlements, 1)
	require.Equal(t, int32(1), f.transportCalls.Load())
	require.Empty(t, r.resp.envs)
	require.Zero(t, pending.size())
	require.Zero(t, r.claim.calls)
}

func TestReservedEnqueueRechecksExpiry(t *testing.T) {
	for _, c := range []struct {
		name    string
		begin   bool
		headers bool
		elapsed time.Duration
	}{
		{"command expiry during reserve", false, true, time.Second},
		{"command expiry during begin", true, true, time.Second},
		{"reservation budget consumed in reserve RPC", false, false, 5 * time.Second},
		{"reservation budget consumed in begin RPC", true, false, 5 * time.Second},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t, nil)
			f, _ := guardedRig(t, r, func(http.ResponseWriter, *http.Request) {})
			advance := func() { r.now = r.now.Add(c.elapsed) }
			headers := routed()
			if c.headers {
				headers[cmddownlink.HeaderCommandExpires] = r.now.Add(time.Second).Format(time.RFC3339)
			}
			if c.begin {
				f.onBegin = advance
			} else {
				f.onReserve = advance
			}
			require.True(t, r.handle(t, subject, envelope(t, goodParams), headers).acked)
			require.Zero(t, f.transportCalls.Load())
			require.Len(t, f.settlements, 1)
			require.Equal(t, handoff.NotSent, f.state)
			require.False(t, f.settlements[0].Rejected)
			if !c.headers {
				require.Empty(t, r.resp.envs, "a live command is not answered: that would fail it for good")
				return
			}
			require.Len(t, r.resp.envs, 1)
			require.Equal(t, cmddownlink.ReachUnsent, r.resp.envs[0].Reach)
			require.JSONEq(t, `{"reason":"EXPIRED"}`, *r.resp.envs[0].Payload)
			require.Equal(t, f.attempt.WinningNonce, r.resp.envs[0].DispatchNonce)
		})
	}
}

func TestReservedEnqueueReturnsALiveCommandItNeverStarted(t *testing.T) {
	for _, c := range []struct {
		name string
		mut  func(*reservationFixture)
	}{
		{"authorization refused before use", func(f *reservationFixture) { f.refuseConsume = true }},
		{"authorization has no budget left", func(f *reservationFixture) { f.startBudget = 0 }},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t, nil)
			f, _ := guardedRig(t, r, func(http.ResponseWriter, *http.Request) {})
			c.mut(f)
			require.True(t, r.handle(t, subject, envelope(t, goodParams), routed()).acked)
			require.Equal(t, handoff.NotSent, f.state, "an unused right must not hold the gate shut")
			require.Len(t, f.settlements, 1)
			require.False(t, f.settlements[0].Rejected)
			require.Empty(t, r.resp.envs)
			if f.late != nil {
				require.Error(t, f.late(time.Now().Add(time.Second)), "a callback after Consume returned")
			}
			require.Zero(t, f.transportCalls.Load())
		})
	}
}

// An authorization that does not answer this holder's own begin is never
// consumed. The begin is committed, so the attempt is settled with its digest.
func TestReservedEnqueueRefusesAnAuthorizationForAnotherSend(t *testing.T) {
	for name, alter := range map[string]func(*reservationFixture){
		"another begin": func(f *reservationFixture) {
			f.alterAnswer = func(a *handoff.Authorization) { a.SendHash[0]++ }
		},
		"another holder": func(f *reservationFixture) {
			f.alterAnswer = func(a *handoff.Authorization) { a.Holder.BootID = "another-boot" }
		},
		"no budget": func(f *reservationFixture) {
			f.alterAnswer = func(a *handoff.Authorization) { a.Remaining = 0 }
		},
		"bad signature": func(f *reservationFixture) { f.verifyErr = errors.New("bad signature") },
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, nil)
			f, _ := guardedRig(t, r, func(http.ResponseWriter, *http.Request) {})
			alter(f)
			require.True(t, r.handle(t, subject, envelope(t, goodParams), routed()).acked)
			require.Zero(t, f.consumes)
			require.Zero(t, f.transportCalls.Load())
			require.Equal(t, handoff.NotSent, f.state)
			require.Len(t, f.settlements, 1)
			require.Equal(t, f.sendHash, f.settlements[0].SendHash)
			require.False(t, f.settlements[0].Rejected)
			require.Empty(t, r.resp.envs, "a live command is not answered: that would fail it for good")
		})
	}
}

// Only the network server's own refusal is a rejection, on every kind of link.
func TestOnlyANetworkServerRefusalIsRejected(t *testing.T) {
	for name, classify := range map[string]func(int, []byte, error, string) (string, error){
		"ChirpStack": classifyChirpStackResponse, "The Things Stack": classifyTTSResponse, "webhook": classifyWebhookResponse,
	} {
		for status, want := range map[int]bool{400: true, 403: true, 404: true, 429: true, 302: false, 408: false, 499: false, 500: false, 503: false} {
			_, err := classify(status, nil, nil, "key")
			outcome, rejected, _ := enqueueObservation("", err)
			require.Equal(t, want, rejected, "%s %d", name, status)
			require.Equal(t, want, outcome == handoff.DefinitiveNoSend, "%s %d", name, status)
		}
		_, err := classify(400, []byte("{"), io.ErrUnexpectedEOF, "key")
		_, rejected, _ := enqueueObservation("", err)
		require.False(t, rejected, "%s: an answer that could not be read", name)
	}
	for _, err := range []error{
		errEnqueueExpired, errSendForgone, unsupportedNetworkServer(connectorspec.LoRaWANDownlinkTarget{}),
		classifyTransport(egress.ErrBlocked, false), classifyTransport(errors.New("dial"), false),
	} {
		outcome, rejected, _ := enqueueObservation("", err)
		require.Equal(t, handoff.DefinitiveNoSend, outcome, err)
		require.False(t, rejected, err)
	}
}

func TestReservedEnqueueRefusesASettlementReplyWithANonce(t *testing.T) {
	r := newRig(t, nil)
	f, _ := guardedRig(t, r, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"id":"queue-id"}`) })
	f.statusNonce = "someone else's read"
	require.False(t, r.handle(t, subject, envelope(t, goodParams), routed()).acked)
	require.Equal(t, int32(1), f.transportCalls.Load())
	require.Empty(t, r.resp.envs)
}

func TestReservedEnqueueSendsOnceWhenTheAuthorizationCallsTwice(t *testing.T) {
	r := newRig(t, nil)
	f, _ := guardedRig(t, r, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"id":"queue-id"}`) })
	f.callTwice = true
	require.True(t, r.handle(t, subject, envelope(t, goodParams), routed()).acked)
	require.Equal(t, int32(1), f.transportCalls.Load())
	require.Equal(t, handoff.HandedOff, f.state)
}

func TestReservedEnqueueNeedsAnAdmittingResult(t *testing.T) {
	for _, result := range []control.Outcome{"", control.OutcomeWouldRefuse, control.OutcomeWouldDefer, control.OutcomeUnknown} {
		r := newRig(t, nil)
		f, _ := guardedRig(t, r, func(http.ResponseWriter, *http.Request) {})
		f.result = result
		require.False(t, r.handle(t, subject, envelope(t, goodParams), routed()).acked)
		require.Zero(t, f.begins, result)
		require.Zero(t, f.transportCalls.Load(), result)
	}
}

// An HTTP/2 stream may be resubmitted, so the one-shot request is HTTP/1. Cloning
// the shared transport copies its h2 offer, which must not reach such a server.
func TestOneShotRequestStaysOnHTTP1AgainstAnHTTP2Server(t *testing.T) {
	protos := make(chan int, 2)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		protos <- req.ProtoMajor
		_, _ = io.WriteString(w, `{"id":"queue-id"}`)
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)
	c := NewChirpStackWithTransport(srv.Client().Transport)
	_, err := c.Enqueue(context.Background(), target(t, srv.URL), "0102030405060708", Params{FPort: 1, Data: []byte{1}}, time.Time{})
	require.NoError(t, err)
	require.Equal(t, 2, <-protos, "the shared transport negotiated HTTP/2")

	request, err := c.prepareEnqueue(context.Background(), target(t, srv.URL), "0102030405060708", Params{FPort: 1, Data: []byte{1}}, time.Time{})
	require.NoError(t, err)
	_, err = request.prepareOneShot()
	require.NoError(t, err)
	id, err := request.send(context.Background(), true, time.Time{})
	require.NoError(t, err)
	require.Equal(t, "queue-id", id)
	require.Equal(t, 1, <-protos)
}

func TestReservedEnqueueRefusesAnotherAttemptsReservation(t *testing.T) {
	for name, alter := range map[string]func(*handoff.Attempt){
		"tenant":      func(a *handoff.Attempt) { a.Request.Binding.Activation.Tenant = "other" },
		"incarnation": func(a *handoff.Attempt) { a.Request.Binding.Incarnation++ },
		"command":     func(a *handoff.Attempt) { a.Request.CommandToken = "cmd-2" },
		"device":      func(a *handoff.Attempt) { a.DeviceToken = "dev-2" },
		"holder":      func(a *handoff.Attempt) { a.Holder.BootID = "another-boot" },
		"spent nonce": func(a *handoff.Attempt) { a.WinningNonce = a.Request.PreviousNonce },
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, nil)
			f, _ := guardedRig(t, r, func(http.ResponseWriter, *http.Request) {})
			f.alterReserved = alter
			require.False(t, r.handle(t, subject, envelope(t, goodParams), routed()).acked)
			require.Zero(t, f.begins)
			require.Zero(t, f.transportCalls.Load())
			require.Empty(t, f.settlements)
			require.Empty(t, r.resp.envs)
		})
	}
}

func TestReservedEnqueueDoesNotAnswerOnAnotherTenantsSettlement(t *testing.T) {
	r, pending := newConfirmedRig(t)
	f, _ := guardedRig(t, r, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"id":"queue-id"}`) })
	f.alterSettled = func(a *handoff.Attempt) { a.Request.Binding.Activation.Tenant = "other" }
	require.False(t, r.handle(t, subject, envelope(t, confirmedParams), routed()).acked)
	require.Equal(t, int32(1), f.transportCalls.Load())
	require.Empty(t, r.resp.envs)
	require.Zero(t, pending.size())
}

// brokenConn fails part-way through the first write, before the headers are out.
type brokenConn struct{ net.Conn }

func (c brokenConn) Write(b []byte) (int, error) {
	n, _ := c.Conn.Write(b[:min(len(b), 16)])
	return n, errors.New("connection reset")
}

func TestReservedEnqueuePartialHeaderWriteIsUnknown(t *testing.T) {
	r := newRig(t, nil)
	f, _ := guardedRig(t, r, func(http.ResponseWriter, *http.Request) {})
	r.a.sender = Router{ChirpStack: NewChirpStackWithTransport(&http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			c, err := (&net.Dialer{}).DialContext(ctx, network, addr)
			return brokenConn{c}, err
		}})}
	require.True(t, r.handle(t, subject, envelope(t, goodParams), routed()).acked)
	require.Equal(t, handoff.Unknown, f.state)
	require.Equal(t, cmddownlink.ReachUnanswered, r.resp.envs[0].Reach)
}

// The start deadline holds through the dial: a request still waiting for its
// connection when the deadline passes is cancelled before any byte can leave,
// and the attempt is settled NOT_SENT. Without the deadline on the request
// the slow dial completes and the enqueue goes out late.
func TestReservedEnqueueStartDeadlineHoldsThroughTheDial(t *testing.T) {
	r := newRig(t, nil)
	f, _ := guardedRig(t, r, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"id":"queue-id"}`) })
	f.startBudget = 100 * time.Millisecond
	r.a.sender = Router{ChirpStack: NewChirpStackWithTransport(&http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			select { // a dial that outlasts the start budget
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(10 * f.startBudget):
			}
			return (&net.Dialer{}).DialContext(ctx, network, addr)
		}})}
	r.handle(t, subject, envelope(t, goodParams), routed())
	require.Zero(t, f.transportCalls.Load(), "the enqueue started after its start deadline")
	require.Equal(t, handoff.NotSent, f.state)
}
