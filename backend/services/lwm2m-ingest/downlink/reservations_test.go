// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package downlink

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/plgd-dev/go-coap/v3/message"
	"github.com/plgd-dev/go-coap/v3/message/codes"
	"github.com/plgd-dev/go-coap/v3/message/pool"
	"github.com/plgd-dev/go-coap/v3/mux"
	"github.com/plgd-dev/go-coap/v3/udp/coder"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
)

func TestReservedLiveRequiresBegin(t *testing.T) {
	for _, tc := range []struct {
		name string
		lost bool
	}{{"authorized", false}, {"lost begin reply", true}} {
		t.Run(tc.name, func(t *testing.T) {
			h := newReservationHarness(t, CommandRead)
			h.beginLost = tc.lost
			h.live(context.Background())
			require.Equal(t, handoff.SiteLwM2MLive, h.attempt.Request.Site)
			require.Equal(t, "broker-nonce", h.attempt.Request.PreviousNonce)
			require.Equal(t, 1, h.begins)
			if tc.lost {
				require.Empty(t, h.sent)
				require.Empty(t, h.settlements)
				require.Equal(t, 1, h.statusReads)
				return
			}
			require.Len(t, h.sent, 1)
			require.Equal(t, h.wireHash, datagramHash(h.sent))
			require.Equal(t, []handoff.Outcome{handoff.ConfirmedHandoff}, h.settlements)
			require.Equal(t, "winner-live", h.d.responses.(*fakePublisher).sent[0].env.DispatchNonce)
		})
	}
}

func TestReservedWakeAuthorizesEveryRow(t *testing.T) {
	for _, tc := range []struct {
		name string
		deny bool
	}{{"two rows", false}, {"second row denied", true}} {
		t.Run(tc.name, func(t *testing.T) {
			h := newReservationHarness(t, CommandRead)
			if tc.deny {
				h.denied = "second"
			}
			h.d.fetcher = &reservationFetcher{rows: []DrainCommand{
				{Token: "first", Name: h.name, Payload: h.payload, Status: statusParked},
				{Token: "second", Name: h.name, Payload: h.payload, Status: statusParked},
			}}
			res := h.d.drain(context.Background(), drainJob{tenant: "t", deviceToken: "device"})
			require.Len(t, h.reserveRequests, 2)
			for _, request := range h.reserveRequests {
				require.Equal(t, handoff.SiteLwM2MWake, request.Site)
				require.Equal(t, "parked-"+request.CommandToken, request.PreviousNonce)
			}
			require.NotEqual(t, h.reserveRequests[0].Binding.RequestID, h.reserveRequests[1].Binding.RequestID)
			if tc.deny {
				require.True(t, res.failed)
				require.Len(t, h.sent, 1)
				require.Equal(t, 1, h.begins)
			} else {
				require.False(t, res.failed)
				require.Len(t, h.sent, 2)
				require.Equal(t, 2, h.begins)
			}
		})
	}
}

func TestReservedEvictionDistinguishesBeforeAndDuringCoAP(t *testing.T) {
	t.Run("before begin", func(t *testing.T) {
		h := newReservationHarness(t, CommandRead)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		h.onReserve = cancel
		h.live(ctx)
		require.Zero(t, h.begins)
		require.Empty(t, h.sent)
		require.Equal(t, []handoff.Outcome{handoff.DefinitiveNoSend}, h.settlements)
	})
	t.Run("after begin, before wire", func(t *testing.T) {
		h := newReservationHarness(t, CommandRead)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		h.onBegin = cancel
		h.live(ctx)
		require.Equal(t, 1, h.begins)
		require.Empty(t, h.sent)
		require.Equal(t, []handoff.Outcome{handoff.DefinitiveNoSend}, h.settlements)
	})
	t.Run("during exchange", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			h := newReservationHarness(t, CommandRead)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			started := make(chan struct{})
			h.onSend = func(ctx context.Context) error {
				close(started)
				<-ctx.Done()
				return ctx.Err()
			}
			done := make(chan struct{})
			go func() {
				defer close(done)
				h.live(ctx)
			}()
			<-started
			cancel()
			<-done
			require.Len(t, h.sent, 1)
			require.Equal(t, []handoff.Outcome{handoff.Indeterminate}, h.settlements)
		})
	})
}

func TestReservedDeviceInfoChecksBudgetBetweenGETs(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newReservationHarness(t, CommandReadDeviceInfo)
		h.remaining = time.Second
		h.onSend = func(context.Context) error {
			require.Empty(t, h.settlements, "the reservation is outstanding during every GET")
			time.Sleep(time.Second)
			return nil
		}
		h.live(context.Background())
		require.Equal(t, []string{"/3/0/0"}, h.paths)
		require.Equal(t, 1, h.begins)
		require.Equal(t, []handoff.Outcome{handoff.ConfirmedHandoff}, h.settlements,
			"the only exchange that started was answered, so nothing is outstanding")
		answer := h.answers()
		require.Len(t, answer, 1)
		require.True(t, answer[0].Success)
		require.Contains(t, *answer[0].Payload, "not read: "+errSendWindow.Error())
	})
}

func TestReservedDeviceInfoLosesASecondGET(t *testing.T) {
	h := newReservationHarness(t, CommandReadDeviceInfo)
	h.onSend = func(context.Context) error {
		if len(h.sent) == 2 {
			return errors.New("lost CoAP response")
		}
		return nil
	}
	h.live(context.Background())
	require.Len(t, h.sent, 2)
	require.Equal(t, []handoff.Outcome{handoff.Indeterminate}, h.settlements)
}

func TestReservedDeviceInfoSettlesAfterLastGET(t *testing.T) {
	h := newReservationHarness(t, CommandReadDeviceInfo)
	h.onSend = func(context.Context) error {
		require.Empty(t, h.settlements)
		return nil
	}
	h.live(context.Background())
	require.Len(t, h.sent, len(deviceInfoResources))
	require.Equal(t, h.wireHash, datagramHash(h.sent))
	require.Equal(t, []handoff.Outcome{handoff.ConfirmedHandoff}, h.settlements)
}

func TestReservedLostAcknowledgementDoesNotSendAgain(t *testing.T) {
	h := newReservationHarness(t, CommandRead)
	h.onSend = func(context.Context) error { return errors.New("lost CoAP response") }
	h.settleLost = true
	h.live(context.Background())
	require.Len(t, h.sent, 1)
	require.Equal(t, []handoff.Outcome{handoff.Indeterminate}, h.settlements)
	require.Len(t, h.outbox, 1)
	require.NoError(t, h.d.reservations.replaySettlement(context.Background(), h.outbox[0]))
	h.live(context.Background()) // Redelivery of the original broker nonce.
	require.Len(t, h.sent, 1)
	require.Equal(t, 1, h.begins)
	require.Empty(t, h.outbox)
	require.Equal(t, []handoff.Outcome{handoff.Indeterminate, handoff.Indeterminate}, h.settlements)
}

// The holder checks CD's signed answer against its own begin before using it.
func TestReservedAuthorizationIsCheckedBeforeUse(t *testing.T) {
	other := handoff.Producer{Workload: "lwm2m-ingest", BootID: "another-process"}
	for _, tc := range []struct {
		name   string
		change func(*reservationHarness)
	}{
		{"another begin", func(h *reservationHarness) { h.authorize = func(a *handoff.Authorization) { a.SendHash[0] ^= 1 } }},
		{"another holder", func(h *reservationHarness) { h.authorize = func(a *handoff.Authorization) { a.Holder = other } }},
		{"no time left", func(h *reservationHarness) { h.authorize = func(a *handoff.Authorization) { a.Remaining = 0 } }},
		{"bad signature", func(h *reservationHarness) { h.authorizationErr = errors.New("bad signature") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newReservationHarness(t, CommandRead)
			tc.change(h)
			h.live(context.Background())
			require.Equal(t, 1, h.begins)
			require.Zero(t, h.consumes, "the right must not be used")
			require.Empty(t, h.sent)
			require.Equal(t, []handoff.Outcome{handoff.DefinitiveNoSend}, h.settlements)
			require.Equal(t, sha256.Sum256(h.wireHash[:]), [32]byte(h.settled[0].SendHash), "the committed begin is named")
			require.Empty(t, h.answers())
		})
	}
}

func TestReservedUnusedRightIsSettledAndClosed(t *testing.T) {
	h := newReservationHarness(t, CommandRead)
	h.refuseConsume = true
	h.live(context.Background())
	require.Equal(t, []handoff.Outcome{handoff.DefinitiveNoSend}, h.settlements)
	require.NotZero(t, h.settled[0].SendHash)
	require.Error(t, h.late(time.Now().Add(time.Minute)), "a callback after Consume returned")
	require.Empty(t, h.sent)
}

func TestReservedRefusesANonAdmittingResult(t *testing.T) {
	for _, tc := range []struct {
		result control.Outcome
		sends  int
	}{{control.OutcomeAdmitted, 1}, {control.OutcomeManualOverHold, 1}, {"", 0}, {"SOMETHING_ELSE", 0}} {
		t.Run(string(tc.result), func(t *testing.T) {
			h := newReservationHarness(t, CommandRead)
			h.result = tc.result
			h.live(context.Background())
			require.Len(t, h.sent, tc.sends)
			require.Equal(t, tc.sends, h.begins)
		})
	}
}

func TestReservedRefusesAMismatchedReservation(t *testing.T) {
	for name, change := range map[string]func(*handoff.Attempt){
		"another request":   func(a *handoff.Attempt) { a.Request.CommandToken = "other" },
		"another holder":    func(a *handoff.Attempt) { a.Holder.BootID = "other" },
		"another device":    func(a *handoff.Attempt) { a.DeviceToken = "other" },
		"another command":   func(a *handoff.Attempt) { a.Point = CommandReboot },
		"another payload":   func(a *handoff.Attempt) { a.PayloadHash[0] ^= 1 },
		"the nonce it had":  func(a *handoff.Attempt) { a.WinningNonce = a.Request.PreviousNonce },
		"no nonce":          func(a *handoff.Attempt) { a.WinningNonce = "" },
		"no reservation id": func(a *handoff.Attempt) { a.ReservationID = "" },
	} {
		t.Run(name, func(t *testing.T) {
			h := newReservationHarness(t, CommandRead)
			h.changeAttempt = change
			h.live(context.Background())
			require.Len(t, h.reserveRequests, 1)
			require.Zero(t, h.begins)
			require.Empty(t, h.sent)
			require.Empty(t, h.settlements, "another attempt is not this holder's to settle")
		})
	}
}

func TestReservedStopsWhenTheSessionChanges(t *testing.T) {
	h := newReservationHarness(t, CommandReadDeviceInfo)
	h.onSend = func(context.Context) error {
		h.replacedBy = &reservationConn{h: h}
		return nil
	}
	h.live(context.Background())
	require.Len(t, h.sent, 1)
	require.Equal(t, []handoff.Outcome{handoff.ConfirmedHandoff}, h.settlements)
}

// A command the adapter will never send has to be answered: settled alone, it
// would go back to the queue and be reserved again until it expired.
func TestReservedBadCommandIsAnsweredAsUnsent(t *testing.T) {
	h := newReservationHarness(t, CommandRead)
	h.payload = []byte(`{"path":"not a path"}`)
	ack := h.live(context.Background())
	require.Zero(t, h.begins)
	require.Equal(t, []handoff.Outcome{handoff.DefinitiveNoSend}, h.settlements)
	require.Zero(t, h.settled[0].SendHash)
	answer := h.answers()
	require.Len(t, answer, 1)
	require.False(t, answer[0].Success)
	require.Equal(t, reachUnsent, answer[0].Reach)
	require.Equal(t, "winner-live", answer[0].DispatchNonce)
	require.True(t, ack.acked())
}

// The answer of the device, or its silence, is reported like on the ordinary
// path. A refusal by the device is a handoff, never a server rejection.
func TestReservedReportsWhatTheDeviceDid(t *testing.T) {
	t.Run("no answer", func(t *testing.T) {
		h := newReservationHarness(t, CommandRead)
		h.onSend = func(context.Context) error { return errors.New("lost CoAP response") }
		ack := h.live(context.Background())
		require.Equal(t, []handoff.Outcome{handoff.Indeterminate}, h.settlements)
		require.Equal(t, reachUnanswered, h.answers()[0].Reach)
		require.True(t, ack.acked())
	})
	t.Run("refused by the device", func(t *testing.T) {
		h := newReservationHarness(t, CommandRead)
		h.code = codes.MethodNotAllowed
		h.live(context.Background())
		require.Equal(t, []handoff.Outcome{handoff.ConfirmedHandoff}, h.settlements)
		require.False(t, h.answers()[0].Success)
	})
	t.Run("settlement reply lost", func(t *testing.T) {
		h := newReservationHarness(t, CommandRead)
		h.settleLost = true
		h.live(context.Background())
		require.Len(t, h.outbox, 1)
		require.True(t, h.answers()[0].Success, "the device's answer does not wait for the receipt")
	})
	t.Run("evicted", func(t *testing.T) {
		h := newReservationHarness(t, CommandRead)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		h.onSend = func(context.Context) error { cancel(); return ctx.Err() }
		h.live(ctx)
		require.Empty(t, h.answers())
	})
}

func TestReservedSettlementReplyMustNotAnswerAnotherRead(t *testing.T) {
	h := newReservationHarness(t, CommandRead)
	h.statusNonce = "a-reconciler-read"
	h.live(context.Background())
	require.Len(t, h.outbox, 1, "the receipt stays for replay")
}

// Nothing newer for the device may overtake a command that was not sent.
func TestReservedLiveFailureGatesTheDevice(t *testing.T) {
	h := newReservationHarness(t, CommandRead)
	h.d.metrics = liveMetrics()
	h.denied = "live"
	shards := make([]*shardState, h.d.workers)
	for i := range shards {
		shards[i] = newShardState()
	}
	h.d.shardsPtr.Store(&shards)
	ack := h.live(context.Background())
	require.False(t, ack.acked())
	require.Equal(t, 1.0, testutil.ToFloat64(h.d.metrics.LiveClaimErrors))
	g := h.d.shardFor("device").devs[deviceKey{"t", "device"}]
	require.NotNil(t, g)
	require.True(t, g.gated)
	require.Contains(t, g.unsettled, "live")
}

func TestReservedLiveWithoutADispatchNonceIsDropped(t *testing.T) {
	h := newReservationHarness(t, CommandRead)
	ack := newAck()
	payload := json.RawMessage(h.payload)
	h.d.dispatch(context.Background(), work{tenant: "t", msg: messaging.NewConsumedMessage("", nil, 1, nil, ack),
		env: deliveryEnvelope{Token: "live", DeviceToken: "device", Name: h.name, Payload: &payload}})
	require.Empty(t, h.reserveRequests)
	require.True(t, ack.acked())
}

// Silence from the device ends that row only, as on the ordinary drain.
func TestReservedWakeContinuesAfterAnUnansweredRow(t *testing.T) {
	h := newReservationHarness(t, CommandRead)
	h.onSend = func(context.Context) error {
		if len(h.sent) == 1 {
			return errors.New("lost CoAP response")
		}
		return nil
	}
	h.d.fetcher = &reservationFetcher{rows: []DrainCommand{
		{Token: "first", Name: h.name, Status: statusParked}, {Token: "second", Name: h.name, Status: statusParked},
	}}
	res := h.d.drain(context.Background(), drainJob{tenant: "t", deviceToken: "device"})
	require.False(t, res.failed)
	require.Equal(t, []handoff.Outcome{handoff.Indeterminate, handoff.ConfirmedHandoff}, h.settlements)
}

func TestReservedWakeStopsWhenEvicted(t *testing.T) {
	h := newReservationHarness(t, CommandRead)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.onReserve = cancel
	h.d.fetcher = &reservationFetcher{rows: []DrainCommand{{Token: "first", Name: h.name, Status: statusParked}}}
	res := h.d.drain(ctx, drainJob{tenant: "t", deviceToken: "device"})
	require.True(t, res.stopped)
	require.False(t, res.failed)
}

type reservationHarness struct {
	t               *testing.T
	d               *Dispatcher
	name            string
	payload         []byte
	remaining       time.Duration
	onReserve       func()
	onBegin         func()
	onSend          func(context.Context) error
	denied          string
	beginLost       bool
	settleLost      bool
	begins          int
	statusReads     int
	attempt         handoff.Attempt
	state           handoff.AttemptState
	reserveRequests []handoff.ReserveRequest
	wireHash        handoff.Digest
	settlements     []handoff.Outcome
	outbox          []handoff.Envelope[handoff.Settlement]
	sent            [][]byte
	paths           []string

	result           control.Outcome
	code             codes.Code
	authorize        func(*handoff.Authorization)
	authorizationErr error
	refuseConsume    bool
	consumes         int
	late             func(time.Time) error
	statusNonce      string
	changeAttempt    func(*handoff.Attempt)
	replacedBy       *reservationConn
	settled          []handoff.Settlement
}

var testHolder = handoff.Producer{Workload: "lwm2m-ingest", BootID: "this-process"}

func (h *reservationHarness) answers() []responseEnvelope {
	return h.d.responses.(*fakePublisher).responses()
}

type reservationFetcher struct{ rows []DrainCommand }

func (f *reservationFetcher) Pending(context.Context, string, string, int) ([]DrainCommand, error) {
	return f.rows, nil
}

type reservationConn struct {
	mux.Conn
	h   *reservationHarness
	mid int32
}

func (c *reservationConn) Lookup(string, string) (mux.Conn, Reach) {
	if c.h.replacedBy != nil {
		return c.h.replacedBy, ReachLive
	}
	return c, ReachLive
}

func (c *reservationConn) NewGetRequest(ctx context.Context, path string, _ ...message.Option) (*pool.Message, error) {
	m := pool.NewMessage(ctx)
	return m, m.SetupGet(path, []byte{byte(c.mid + 1)})
}

func (c *reservationConn) Get(ctx context.Context, path string, opts ...message.Option) (*pool.Message, error) {
	m, err := c.NewGetRequest(ctx, path, opts...)
	if err != nil {
		return nil, err
	}
	m.SetType(message.NonConfirmable)
	c.mid++
	m.SetMessageID(c.mid)
	return c.Do(m)
}

func (c *reservationConn) Do(req *pool.Message) (*pool.Message, error) {
	h := c.h
	require.Equal(h.t, handoff.InFlight, h.state, "wire operation requires a successful begin")
	require.Equal(h.t, message.NonConfirmable, req.Type(), "go-coap must not retransmit")
	p, err := req.Path()
	require.NoError(h.t, err)
	h.paths = append(h.paths, p)
	b, err := req.MarshalWithEncoder(coder.DefaultCoder)
	require.NoError(h.t, err)
	h.sent = append(h.sent, bytes.Clone(b))
	if h.onSend != nil {
		if err := h.onSend(req.Context()); err != nil {
			return nil, err
		}
	}
	return (&opConn{code: h.code, respBdy: []byte("value")}).record("GET", p, message.TextPlain, nil)
}

func (*reservationConn) ReleaseMessage(*pool.Message) {}

func newReservationHarness(t *testing.T, name string) *reservationHarness {
	t.Helper()
	h := &reservationHarness{t: t, name: name, payload: []byte(`{"path":"/3/0/9"}`), remaining: time.Minute,
		result: control.OutcomeAdmitted, code: codes.Content}
	c := &reservationConn{h: h}
	h.d = NewDispatcher(nil, &fakePublisher{}, c, NewOps(), nil, nil, Metrics{}, Options{})
	// Only a dispatcher that does not fence its sends reserves: an enforcing build refuses the
	// reservation path outright (TestFenceDoesNotAcceptOldReservation).
	h.d.fenceCommands = false
	h.d.reservations = &dispatchReservations{client: h, proofs: h, outbox: h, singleDatagram: func(mux.Conn) func() int32 {
		return func() int32 { c.mid++; return c.mid }
	}}
	return h
}

func (h *reservationHarness) live(ctx context.Context) *fakeAck {
	payload := json.RawMessage(h.payload)
	ack := newAck()
	h.d.dispatch(ctx, work{tenant: "t", msg: messaging.NewConsumedMessage("", nil, 1, nil, ack), env: deliveryEnvelope{
		Token: "live", DeviceToken: "device", Name: h.name, DispatchNonce: "broker-nonce", Payload: &payload,
	}})
	return ack
}

func (h *reservationHarness) SignReserve(_ context.Context, tenant string, req handoff.ReserveRequest) (handoff.Envelope[handoff.ReserveRequest], []byte, error) {
	req.Binding = handoff.Binding{Activation: control.PolicyStamp{Tenant: tenant}, RequestID: req.CommandToken}
	if req.Site == handoff.SiteLwM2MWake {
		req.PreviousNonce = "parked-" + req.CommandToken
	}
	return handoff.Envelope[handoff.ReserveRequest]{Certificate: handoff.Certification{Producer: testHolder}, Body: req}, h.payload, nil
}

func (h *reservationHarness) ReserveDispatch(_ context.Context, req handoff.Envelope[handoff.ReserveRequest]) (handoff.Envelope[handoff.Reservation], error) {
	h.reserveRequests = append(h.reserveRequests, req.Body)
	if req.Body.CommandToken == h.denied || h.attempt.Request == req.Body {
		return handoff.Envelope[handoff.Reservation]{}, errors.New("no fresh reservation")
	}
	h.attempt = handoff.Attempt{Request: req.Body, Holder: req.Certificate.Producer, Admission: handoff.Admission{Result: h.result}, ReservationID: req.Body.CommandToken, WinningNonce: "winner-" + req.Body.CommandToken,
		DeviceToken: "device", Point: h.name, PayloadHash: sha256.Sum256(h.payload)}
	h.state = handoff.Reserved
	if h.changeAttempt != nil {
		h.changeAttempt(&h.attempt)
	}
	if h.onReserve != nil {
		h.onReserve()
	}
	return handoff.Envelope[handoff.Reservation]{Body: handoff.Reservation{Attempt: h.attempt, Remaining: time.Minute}}, nil
}

func (*reservationHarness) VerifyReservation(context.Context, handoff.Envelope[handoff.Reservation], handoff.ReserveRequest) error {
	return nil
}

func (*reservationHarness) SignBegin(_ context.Context, send handoff.Send) (handoff.Envelope[handoff.Send], handoff.Digest, error) {
	return handoff.Envelope[handoff.Send]{Certificate: handoff.Certification{Producer: testHolder}, Body: send}, sha256.Sum256(send.WireHash[:]), nil
}

func (h *reservationHarness) VerifyAuthorization(_ context.Context, _ handoff.Envelope[handoff.Authorization], begin handoff.Envelope[handoff.Send]) error {
	require.Equal(h.t, h.wireHash, begin.Body.WireHash)
	return h.authorizationErr
}

type testSendOnce struct {
	h      *reservationHarness
	answer handoff.Authorization
}

func (s testSendOnce) Authorization() handoff.Envelope[handoff.Authorization] {
	return handoff.Envelope[handoff.Authorization]{Body: s.answer}
}

func (s testSendOnce) Consume(send func(time.Time) error) error {
	s.h.consumes++
	s.h.late = send
	if s.h.refuseConsume {
		return errors.New("authorization expired")
	}
	return send(time.Now().Add(s.answer.Remaining))
}

func (h *reservationHarness) BeginSend(_ context.Context, send handoff.Envelope[handoff.Send]) (handoff.SendOnce, error) {
	h.begins++
	require.Equal(h.t, []handoff.Attempt{h.attempt}, send.Body.Attempts)
	require.Equal(h.t, handoff.Reserved, h.state)
	h.wireHash = send.Body.WireHash
	h.state = handoff.InFlight
	if h.onBegin != nil {
		h.onBegin()
	}
	answer := handoff.Authorization{SendHash: sha256.Sum256(send.Body.WireHash[:]), Holder: testHolder, Remaining: h.remaining}
	if h.authorize != nil {
		h.authorize(&answer)
	}
	once := testSendOnce{h, answer}
	if h.beginLost {
		return once, errors.New("lost begin response")
	}
	return once, nil
}

func (*reservationHarness) SignSettlement(_ context.Context, s handoff.Settlement) (handoff.Envelope[handoff.Settlement], error) {
	return handoff.Envelope[handoff.Settlement]{Certificate: handoff.Certification{Producer: testHolder}, Body: s}, nil
}

func (h *reservationHarness) SettleDispatch(ctx context.Context, s handoff.Envelope[handoff.Settlement]) (handoff.Envelope[handoff.Status], error) {
	require.NoError(h.t, ctx.Err(), "settlement survives leader cancellation")
	require.Contains(h.t, h.outbox, s)
	require.Equal(h.t, h.attempt, s.Body.Attempt)
	h.state = handoff.AttemptState(s.Body.Outcome)
	require.True(h.t, s.Body.Valid())
	require.False(h.t, s.Body.Rejected, "a device answer, expiry or local failure is no server refusal")
	h.settled = append(h.settled, s.Body)
	h.settlements = append(h.settlements, s.Body.Outcome)
	if h.settleLost {
		h.settleLost = false
		return handoff.Envelope[handoff.Status]{}, errors.New("lost settlement reply")
	}
	return handoff.Envelope[handoff.Status]{Body: handoff.Status{Attempt: h.attempt, State: h.state, Disposition: dispositionFor(h.state), Nonce: h.statusNonce}}, nil
}

func (*reservationHarness) SignStatusQuery(_ context.Context, b handoff.Binding) (handoff.Envelope[handoff.Binding], error) {
	return handoff.Envelope[handoff.Binding]{Body: b}, nil
}

func (*reservationHarness) VerifyStatus(context.Context, handoff.Envelope[handoff.Status], handoff.Binding) error {
	return nil
}

func (h *reservationHarness) GetDispatchAttempt(_ context.Context, _ handoff.Envelope[handoff.Binding]) (handoff.Envelope[handoff.Status], error) {
	h.statusReads++
	return handoff.Envelope[handoff.Status]{Body: handoff.Status{Attempt: h.attempt, State: h.state, Disposition: dispositionFor(h.state)}}, nil
}

func (h *reservationHarness) Save(_ context.Context, signed handoff.Envelope[handoff.Settlement]) error {
	h.outbox = append(h.outbox, signed)
	return nil
}

func (h *reservationHarness) Complete(_ context.Context, got handoff.Envelope[handoff.Settlement]) error {
	require.Equal(h.t, h.outbox[0], got)
	h.outbox = h.outbox[1:]
	return nil
}

// dispositionFor is the disposition CD signs beside a state: every status carries one.
func dispositionFor(s handoff.AttemptState) handoff.Disposition {
	if s == handoff.HandedOff {
		return handoff.Disposition{Kind: handoff.Confirmed}
	}
	return handoff.Disposition{Kind: handoff.NoHandoff}
}

func datagramHash(datagrams [][]byte) handoff.Digest {
	var b bytes.Buffer
	for _, datagram := range datagrams {
		_ = binary.Write(&b, binary.BigEndian, uint32(len(datagram)))
		b.Write(datagram)
	}
	return sha256.Sum256(b.Bytes())
}
