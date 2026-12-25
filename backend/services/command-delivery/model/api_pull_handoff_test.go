// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/handoff"
)

var errPullTestIO = errors.New("test connection dropped")

type pullHandoffFake struct {
	t             *testing.T
	api           *Api
	requests      []handoff.ReserveRequest
	attempts      map[string]handoff.Attempt
	states        map[string]handoff.AttemptState
	refuse        map[string]error
	remaining     map[string]time.Duration
	afterReserve  func()
	beginErr      error
	beginCalls    []handoff.Send
	beginDeadline time.Time
	lookupCount   int
	evidence      []PullHandoffEvidence
	outbox        []handoff.Envelope[handoff.Settlement]
	settled       []handoff.Settlement
	completed     int
	tamper        func(*handoff.Attempt)
	tamperStatus  func(*handoff.Status)
	zeroSendHash  bool
	consumeTwice  bool
	grant         *pullFakeOnce
	authorization func(*handoff.Envelope[handoff.Authorization])
}

func pullHandoffFixture(t *testing.T) (*Api, context.Context, PullHandoffClient, *pullHandoffFake) {
	api, ctx := pullApi(t)
	fake := &pullHandoffFake{t: t, api: api, attempts: make(map[string]handoff.Attempt),
		states: make(map[string]handoff.AttemptState), refuse: make(map[string]error), remaining: make(map[string]time.Duration)}
	binding := handoff.Binding{Activation: control.PolicyStamp{Tenant: "A", Epoch: 1, Revision: 1}, Incarnation: 1, GateSequence: 1}
	return api, ctx, PullHandoffClient{Reservations: fake, Proofs: fake, Outbox: fake, Binding: binding}, fake
}

func (f *pullHandoffFake) SignReserve(_ context.Context, value handoff.ReserveRequest) (handoff.Envelope[handoff.ReserveRequest], error) {
	return handoff.Envelope[handoff.ReserveRequest]{Body: value,
		Certificate: handoff.Certification{Producer: handoff.Producer{Workload: "event-sources", BootID: "test-boot"}}}, nil
}

func (f *pullHandoffFake) ReserveDispatch(ctx context.Context, signed handoff.Envelope[handoff.ReserveRequest]) (handoff.Envelope[handoff.Reservation], error) {
	var reply handoff.Envelope[handoff.Reservation]
	req := signed.Body
	f.requests = append(f.requests, req)
	if err := f.refuse[req.CommandToken]; err != nil {
		return reply, err
	}
	for id, a := range f.attempts {
		if a.Request.CommandToken == req.CommandToken && (f.states[id] == handoff.InFlight || f.states[id] == handoff.Unknown) {
			return reply, errControlDeferred
		}
	}
	rows, err := f.api.CommandsByToken(ctx, []string{req.CommandToken})
	require.NoError(f.t, err)
	require.Len(f.t, rows, 1)
	before := rows[0]
	require.Equal(f.t, before.DispatchNonce.String, req.PreviousNonce)
	require.Equal(f.t, handoff.HTTPPull, req.Transport)
	require.Equal(f.t, handoff.SiteHTTPPull, req.Site)
	won, err := f.api.claimForPull(ctx, before, before.DeviceToken)
	require.NoError(f.t, err)
	require.NotNil(f.t, won)
	attempt := handoff.Attempt{Request: req, ReservationID: uuid.NewString(), Holder: signed.Certificate.Producer,
		CommandID: won.ID, CreatedAt: won.CreatedAt, DeviceToken: won.DeviceToken, DeviceID: 1,
		Point: won.Name, Effect: commandEffect(*won), Admission: handoff.Admission{Result: control.OutcomeAdmitted},
		Number: int64(won.DeliveryAttempts.Int32), PreviousStatus: before.Status, WinningNonce: won.DispatchNonce.String}
	if won.Payload != nil {
		attempt.PayloadHash = sha256.Sum256(*won.Payload)
	} else {
		attempt.PayloadHash = sha256.Sum256(nil)
	}
	remaining, set := f.remaining[req.CommandToken]
	if !set {
		remaining = 20 * time.Second
	}
	attempt.StartBefore = time.Now().Add(remaining)
	f.attempts[req.Binding.RequestID] = attempt
	f.states[req.Binding.RequestID] = handoff.Reserved
	if f.afterReserve != nil {
		f.afterReserve()
	}
	if f.tamper != nil {
		f.tamper(&attempt)
	}
	reply.Body = handoff.Reservation{Attempt: attempt, Remaining: remaining}
	return reply, nil
}

func (f *pullHandoffFake) VerifyReservation(_ context.Context, request handoff.Envelope[handoff.ReserveRequest],
	reply handoff.Envelope[handoff.Reservation], payload []byte,
) error {
	require.Equal(f.t, request.Body, reply.Body.Attempt.Request)
	require.Equal(f.t, sha256.Sum256(payload), [sha256.Size]byte(reply.Body.Attempt.PayloadHash))
	return nil
}

func (f *pullHandoffFake) SignBegin(_ context.Context, send handoff.Send) (handoff.Envelope[handoff.Send], handoff.Digest, error) {
	if f.zeroSendHash {
		return handoff.Envelope[handoff.Send]{Body: send}, handoff.Digest{}, nil
	}
	return handoff.Envelope[handoff.Send]{Body: send}, f.beginHash(send), nil
}

func (f *pullHandoffFake) beginHash(send handoff.Send) handoff.Digest {
	b, err := json.Marshal(send)
	require.NoError(f.t, err)
	return sha256.Sum256(b)
}

func (f *pullHandoffFake) BeginSend(ctx context.Context, send handoff.Envelope[handoff.Send]) (handoff.SendOnce, error) {
	f.beginCalls = append(f.beginCalls, send.Body)
	f.beginDeadline, _ = ctx.Deadline()
	for _, a := range send.Body.Attempts {
		id := a.Request.Binding.RequestID
		require.Equal(f.t, f.attempts[id], a)
		require.Equal(f.t, handoff.Reserved, f.states[id])
		f.states[id] = handoff.InFlight
	}
	if f.beginErr != nil {
		return nil, f.beginErr
	}
	f.grant = &pullFakeOnce{twice: f.consumeTwice, auth: handoff.Envelope[handoff.Authorization]{Signature: "cd", Body: handoff.Authorization{
		SendHash: f.beginHash(send.Body), Holder: send.Body.Attempts[0].Holder, Remaining: time.Minute}}}
	if f.authorization != nil {
		f.authorization(&f.grant.auth)
	}
	return f.grant, nil
}

type pullFakeOnce struct {
	used, twice bool
	auth        handoff.Envelope[handoff.Authorization]
}

func (p *pullFakeOnce) Authorization() handoff.Envelope[handoff.Authorization] { return p.auth }

func (f *pullHandoffFake) VerifyAuthorization(_ context.Context, reply handoff.Envelope[handoff.Authorization], begin handoff.Envelope[handoff.Send]) error {
	require.Equal(f.t, f.beginCalls[len(f.beginCalls)-1], begin.Body)
	if reply.Signature != "cd" {
		return errors.New("authorization signature is not CD's")
	}
	return nil
}

func (p *pullFakeOnce) Consume(send func(time.Time) error) error {
	if p.used {
		return errors.New("already consumed")
	}
	p.used = true
	if p.twice { // a wrapper that breaks its own contract
		if err := send(time.Now().Add(time.Minute)); err != nil {
			return err
		}
	}
	return send(time.Now().Add(time.Minute))
}

func (f *pullHandoffFake) SignSettlement(ctx context.Context, settlement handoff.Settlement,
	evidence PullHandoffEvidence,
) (handoff.Envelope[handoff.Settlement], error) {
	require.NoError(f.t, ctx.Err())
	f.evidence = append(f.evidence, evidence)
	data, err := json.Marshal(evidence)
	require.NoError(f.t, err)
	settlement.EvidenceHash = sha256.Sum256(data)
	return handoff.Envelope[handoff.Settlement]{Body: settlement}, nil
}

func (f *pullHandoffFake) Put(_ context.Context, receipt handoff.Envelope[handoff.Settlement]) error {
	f.outbox = append(f.outbox, receipt)
	return nil
}

func (f *pullHandoffFake) Complete(_ context.Context, receipt handoff.Envelope[handoff.Settlement]) error {
	require.Contains(f.t, f.outbox, receipt)
	f.completed++
	return nil
}

func (f *pullHandoffFake) VerifyStatus(_ context.Context, reply handoff.Envelope[handoff.Status], binding handoff.Binding) error {
	if reply.Body.Attempt.Request.Binding != binding {
		return errors.New("status for another request")
	}
	return nil
}

// dispositionFor is the disposition CD signs beside a state: every status carries one.
func dispositionFor(s handoff.AttemptState) handoff.Disposition {
	if s == handoff.HandedOff {
		return handoff.Disposition{Kind: handoff.Confirmed}
	}
	return handoff.Disposition{Kind: handoff.NoHandoff}
}

func (f *pullHandoffFake) SettleDispatch(_ context.Context, receipt handoff.Envelope[handoff.Settlement]) (handoff.Envelope[handoff.Status], error) {
	require.Contains(f.t, f.outbox, receipt)
	f.settled = append(f.settled, receipt.Body)
	state := handoff.AttemptState(receipt.Body.Outcome)
	status := handoff.Status{Attempt: receipt.Body.Attempt, State: state, Disposition: dispositionFor(state)}
	f.states[status.Attempt.Request.Binding.RequestID] = status.State
	if f.tamperStatus != nil {
		f.tamperStatus(&status)
	}
	return handoff.Envelope[handoff.Status]{Body: status}, nil
}

func (f *pullHandoffFake) SignLookup(_ context.Context, binding handoff.Binding) (handoff.Envelope[handoff.Binding], error) {
	return handoff.Envelope[handoff.Binding]{Body: binding}, nil
}

func (f *pullHandoffFake) GetDispatchAttempt(_ context.Context, binding handoff.Envelope[handoff.Binding]) (handoff.Envelope[handoff.Status], error) {
	f.lookupCount++
	id := binding.Body.RequestID
	return handoff.Envelope[handoff.Status]{Body: handoff.Status{Attempt: f.attempts[id], State: f.states[id], Disposition: dispositionFor(f.states[id])}}, nil
}

type pullHandoffWriter struct {
	*httptest.ResponseRecorder
	deadline    time.Time
	writes      int
	shortWrite  bool
	writeErr    error
	flushErr    error
	deadlineErr error
}

func (w *pullHandoffWriter) SetWriteDeadline(deadline time.Time) error {
	w.deadline = deadline
	return w.deadlineErr
}

func (w *pullHandoffWriter) Write(body []byte) (int, error) {
	w.writes++
	if w.writeErr != nil {
		return 0, w.writeErr
	}
	if w.shortWrite {
		body = body[:len(body)/2]
	}
	return w.ResponseRecorder.Write(body)
}

func (w *pullHandoffWriter) FlushError() error {
	w.Flush()
	return w.flushErr
}

func TestReservedPullBindsAllSixteenWinnersToExactResponse(t *testing.T) {
	api, ctx, client, fake := pullHandoffFixture(t)
	enqueuePull(t, api, ctx, "refused", nil, nil)
	fake.refuse["refused"] = errControlDeferred
	for i := 0; i < 17; i++ {
		enqueuePull(t, api, ctx, fmt.Sprintf("c%02d", i), nil, nil)
	}
	w := &pullHandoffWriter{ResponseRecorder: httptest.NewRecorder()}
	started, err := api.serveReservedPull(ctx, w, "d", 17, client)
	require.NoError(t, err)
	require.True(t, started)
	require.Equal(t, 1, w.writes)
	require.True(t, w.Flushed)
	require.Equal(t, 200, w.Code)
	require.Len(t, fake.requests, 17)
	require.Len(t, fake.beginCalls, 1)
	send := fake.beginCalls[0]
	require.Len(t, send.Attempts, 16)
	require.Equal(t, sha256.Sum256(w.Body.Bytes()), [sha256.Size]byte(send.WireHash))
	var body struct{ Commands []pullHandoffWire }
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Len(t, body.Commands, 16)
	require.Len(t, fake.settled, 16)
	require.Equal(t, 16, fake.completed)
	for i, wire := range body.Commands {
		require.Equal(t, fmt.Sprintf("c%02d", i), wire.Token)
		require.Equal(t, wire.Token, send.Attempts[i].Request.CommandToken)
		require.Equal(t, 1, wire.Attempt)
		require.Equal(t, send.Attempts[i], fake.settled[i].Attempt)
		require.Equal(t, fake.beginHash(send), fake.settled[i].SendHash)
		require.Equal(t, handoff.ConfirmedHandoff, fake.settled[i].Outcome)
	}
	assertStatus(t, api, ctx, "c16", CommandQueued)
	assertStatus(t, api, ctx, "refused", CommandQueued)
}

func TestReservedPullKeepsEarlierWinnersOnLaterFailure(t *testing.T) {
	api, ctx, client, fake := pullHandoffFixture(t)
	enqueuePull(t, api, ctx, "winner", nil, nil)
	enqueuePull(t, api, ctx, "error", nil, nil)
	fake.refuse["error"] = errPullTestIO
	w := &pullHandoffWriter{ResponseRecorder: httptest.NewRecorder()}
	started, err := api.serveReservedPull(ctx, w, "d", 0, client)
	require.NoError(t, err)
	require.True(t, started)
	require.Len(t, fake.beginCalls, 1)
	require.Len(t, fake.beginCalls[0].Attempts, 1)
	require.Equal(t, "winner", fake.beginCalls[0].Attempts[0].Request.CommandToken)
	assertStatus(t, api, ctx, "error", CommandQueued)
}

func TestReservedPullPrunesExpiredMemberAndUsesEarliestDeadline(t *testing.T) {
	api, ctx, client, fake := pullHandoffFixture(t)
	for _, token := range []string{"longer", "expired", "earliest"} {
		enqueuePull(t, api, ctx, token, nil, nil)
	}
	fake.remaining["expired"] = 0
	fake.remaining["earliest"] = 3 * time.Second
	w := &pullHandoffWriter{ResponseRecorder: httptest.NewRecorder()}
	started, err := api.serveReservedPull(ctx, w, "d", 0, client)
	require.NoError(t, err)
	require.True(t, started)
	require.Len(t, fake.beginCalls, 1)
	require.Len(t, fake.beginCalls[0].Attempts, 2)
	longer, earliest := fake.beginCalls[0].Attempts[0], fake.beginCalls[0].Attempts[1]
	require.Equal(t, "longer", longer.Request.CommandToken)
	require.Equal(t, "earliest", earliest.Request.CommandToken)
	// The whole batch is bounded by its earliest member, never a later one.
	require.False(t, fake.beginDeadline.After(earliest.StartBefore))
	require.True(t, fake.beginDeadline.Before(longer.StartBefore))
	require.Equal(t, fake.beginDeadline, w.deadline)
	require.NotContains(t, w.Body.String(), "expired")
	require.Len(t, fake.settled, 3)
	require.Equal(t, "expired", fake.settled[0].Attempt.Request.CommandToken)
	require.Equal(t, handoff.DefinitiveNoSend, fake.settled[0].Outcome)
	require.Equal(t, handoff.Digest{}, fake.settled[0].SendHash)
}

func TestReservedPullAppliesByteBudgetBeforeReserve(t *testing.T) {
	api, ctx, client, fake := pullHandoffFixture(t)
	payload := datatypes.JSON(`"` + strings.Repeat("x", 60<<10) + `"`)
	for _, token := range []string{"oversize", "fits-a", "fits-b", "next-poll"} {
		enqueuePull(t, api, ctx, token, nil, nil)
		size := payload
		if token == "oversize" {
			size = datatypes.JSON(`"` + strings.Repeat("x", PullResponseBudget/6) + `"`)
		}
		require.NoError(t, api.RDB.DB(ctx).Model(&Command{}).Where("token = ?", token).Update("payload", size).Error)
	}
	w := &pullHandoffWriter{ResponseRecorder: httptest.NewRecorder()}
	started, err := api.serveReservedPull(ctx, w, "d", 0, client)
	require.NoError(t, err)
	require.True(t, started)
	require.Len(t, fake.requests, 2)
	require.LessOrEqual(t, w.Body.Len(), handoff.MaxPullBytes)
	assertStatus(t, api, ctx, "oversize", CommandFailed)
	assertStatus(t, api, ctx, "next-poll", CommandQueued)
}

func TestReservedPullUncertainWireNeverRefundsAnyMember(t *testing.T) {
	for _, tc := range []struct {
		name   string
		writer pullHandoffWriter
		err    error
	}{
		{"disconnect", pullHandoffWriter{writeErr: errPullTestIO}, errPullTestIO},
		{"short write", pullHandoffWriter{shortWrite: true}, io.ErrShortWrite},
		{"failed flush", pullHandoffWriter{flushErr: errPullTestIO}, errPullTestIO},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api, ctx, client, fake := pullHandoffFixture(t)
			for _, token := range []string{"one", "two"} {
				enqueuePull(t, api, ctx, token, nil, nil)
			}
			w := tc.writer
			w.ResponseRecorder = httptest.NewRecorder()
			started, err := api.serveReservedPull(ctx, &w, "d", 0, client)
			require.ErrorIs(t, err, tc.err)
			require.True(t, started)
			require.Equal(t, 1, w.writes)
			require.Len(t, fake.settled, 2)
			for _, s := range fake.settled {
				require.Equal(t, handoff.Indeterminate, s.Outcome)
				require.Equal(t, handoff.Unknown, fake.states[s.Attempt.Request.Binding.RequestID])
				row, err := api.loadCommand(ctx, s.Attempt.CommandID)
				require.NoError(t, err)
				require.EqualValues(t, 1, row.DeliveryAttempts.Int32)
				require.Equal(t, s.Attempt.WinningNonce, row.DispatchNonce.String)
				ageSent(t, api, ctx, row.Token, 2*PullAckWait)
			}
			started, err = api.serveReservedPull(ctx, &w, "d", 0, client)
			require.NoError(t, err)
			require.False(t, started)
			require.Len(t, fake.beginCalls, 1)
		})
	}
}

func TestReservedPullPreWireCancellationAndLostBeginAreDistinct(t *testing.T) {
	t.Run("disconnect before begin", func(t *testing.T) {
		api, ctx, client, fake := pullHandoffFixture(t)
		enqueuePull(t, api, ctx, "one", nil, nil)
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		fake.afterReserve = cancel
		w := &pullHandoffWriter{ResponseRecorder: httptest.NewRecorder()}
		started, err := api.serveReservedPull(ctx, w, "d", 1, client)
		require.ErrorIs(t, err, context.Canceled)
		require.False(t, started)
		require.Zero(t, w.writes)
		require.Empty(t, fake.beginCalls)
		require.Len(t, fake.settled, 1)
		require.Equal(t, handoff.DefinitiveNoSend, fake.settled[0].Outcome)
	})
	t.Run("lost begin reply", func(t *testing.T) {
		api, ctx, client, fake := pullHandoffFixture(t)
		for _, token := range []string{"one", "two"} {
			enqueuePull(t, api, ctx, token, nil, nil)
		}
		fake.beginErr = errPullTestIO
		w := &pullHandoffWriter{ResponseRecorder: httptest.NewRecorder()}
		started, err := api.serveReservedPull(ctx, w, "d", 0, client)
		require.ErrorIs(t, err, errPullTestIO)
		require.False(t, started)
		require.Zero(t, w.writes)
		require.Len(t, fake.beginCalls, 1)
		require.Equal(t, 2, fake.lookupCount)
		require.Empty(t, fake.settled)
		for _, state := range fake.states {
			require.Equal(t, handoff.InFlight, state)
		}
	})
	t.Run("writer cannot install deadline", func(t *testing.T) {
		api, ctx, client, fake := pullHandoffFixture(t)
		enqueuePull(t, api, ctx, "one", nil, nil)
		w := &pullHandoffWriter{ResponseRecorder: httptest.NewRecorder(), deadlineErr: errPullTestIO}
		started, err := api.serveReservedPull(ctx, w, "d", 1, client)
		require.ErrorIs(t, err, errPullTestIO)
		require.False(t, started)
		require.Zero(t, w.writes)
		require.Len(t, fake.settled, 1)
		require.Equal(t, handoff.DefinitiveNoSend, fake.settled[0].Outcome)
	})
}

func TestReservedRepullHonorsAckHorizonAndAttemptLimit(t *testing.T) {
	api, ctx, client, fake := pullHandoffFixture(t)
	enqueuePull(t, api, ctx, "retry", nil, ptr(int32(2)))
	w := &pullHandoffWriter{ResponseRecorder: httptest.NewRecorder()}
	started, err := api.serveReservedPull(ctx, w, "d", 1, client)
	require.NoError(t, err)
	require.True(t, started)
	started, err = api.serveReservedPull(ctx, w, "d", 1, client)
	require.NoError(t, err)
	require.False(t, started)
	require.Len(t, fake.requests, 1)
	ageSent(t, api, ctx, "retry", 2*PullAckWait)
	w = &pullHandoffWriter{ResponseRecorder: httptest.NewRecorder()}
	started, err = api.serveReservedPull(ctx, w, "d", 1, client)
	require.NoError(t, err)
	require.True(t, started)
	require.Contains(t, w.Body.String(), `"attempt":2`)
	first, second := fake.beginCalls[0].Attempts[0], fake.beginCalls[1].Attempts[0]
	require.Equal(t, first.WinningNonce, second.Request.PreviousNonce)
	require.NotEqual(t, first.WinningNonce, second.WinningNonce)
	require.NotEqual(t, first.Request.Binding.RequestID, second.Request.Binding.RequestID)
	require.NotEqual(t, first.ReservationID, second.ReservationID)
	ageSent(t, api, ctx, "retry", 2*PullAckWait)
	started, err = api.serveReservedPull(ctx, w, "d", 1, client)
	require.NoError(t, err)
	require.False(t, started)
	require.Len(t, fake.requests, 2)
	assertStatus(t, api, ctx, "retry", CommandFailed)
}
