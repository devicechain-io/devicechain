// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package downlink

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"strings"
	"sync/atomic"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/handoff"
	"github.com/plgd-dev/go-coap/v3/message"
	"github.com/plgd-dev/go-coap/v3/message/codes"
	"github.com/plgd-dev/go-coap/v3/message/pool"
	"github.com/plgd-dev/go-coap/v3/mux"
	coder "github.com/plgd-dev/go-coap/v3/udp/coder"
	"github.com/rs/zerolog/log"
)

// The integration wires workload proof handling and a durable settlement
// outbox alongside the frozen CD client. In particular, SignReserve obtains
// the authoritative gate binding, raw command payload and wake claim nonce.
// PARKED rows may retain a nonce. An empty nonce is never a wildcard.
// A broker JSON envelope can compact the stored payload, so validate the
// authoritative raw image against Attempt.PayloadHash before preparing CoAP.
type reservationProofs interface {
	SignReserve(context.Context, string, handoff.ReserveRequest) (handoff.Envelope[handoff.ReserveRequest], []byte, error)
	VerifyReservation(context.Context, handoff.Envelope[handoff.Reservation], handoff.ReserveRequest) error
	SignBegin(context.Context, handoff.Send) (handoff.Envelope[handoff.Send], handoff.Digest, error)
	// VerifyAuthorization checks the certificate, signature and window of CD's
	// answer to this signed begin.
	VerifyAuthorization(ctx context.Context, answer handoff.Envelope[handoff.Authorization], begin handoff.Envelope[handoff.Send]) error
	SignSettlement(context.Context, handoff.Settlement) (handoff.Envelope[handoff.Settlement], error)
	SignStatusQuery(context.Context, handoff.Binding) (handoff.Envelope[handoff.Binding], error)
	VerifyStatus(context.Context, handoff.Envelope[handoff.Status], handoff.Binding) error
}

type settlementOutbox interface {
	Save(context.Context, handoff.Envelope[handoff.Settlement]) error
	Complete(context.Context, handoff.Envelope[handoff.Settlement]) error
}

type dispatchReservations struct {
	client handoff.Reservations
	proofs reservationProofs
	outbox settlementOutbox
	// Verify the DTLS session can send an exact, single CoAP datagram per Do,
	// with automatic blockwise exchanges disabled. No legacy session fallback.
	// Return the session's message ID allocator so prepared messages share
	// the ID space of all traffic on that session.
	singleDatagram func(mux.Conn) func() int32
}

// errSendWindow ends a command whose authorization ran out between two exchanges.
var errSendWindow = errors.New("the send authorization ended first")

// dispatchReserved sends one command under its own reservation. It reports
// whether the command's fate is sealed: it was refused before the wire, or an
// exchange started. Otherwise nothing was sent, or nobody knows yet whether
// the begin committed, and this dispatch must not be tried again as it stands.
func (d *Dispatcher) dispatchReserved(ctx context.Context, tenant, device, token, name, previousNonce string, site handoff.Site) bool {
	// Adapter reservations are unqualified in v2.0. Even a mistakenly
	// wired reservation client must not bypass the two CD route fences.
	if d.fenceCommands {
		return false
	}
	r := d.reservations
	if r.client == nil || r.proofs == nil || r.outbox == nil || r.singleDatagram == nil {
		log.Error().Msg("LwM2M dispatch reservations require command-delivery, a proof and settlement client, and single-datagram CoAP")
		return false
	}
	if site == handoff.SiteLwM2MLive && previousNonce == "" {
		return false
	}
	request := handoff.ReserveRequest{CommandToken: token, PreviousNonce: previousNonce, Transport: handoff.LwM2M, Site: site}
	signed, payload, err := r.proofs.SignReserve(ctx, tenant, request)
	if err != nil {
		log.Debug().Err(err).Str("command", token).Msg("Could not prepare the LwM2M dispatch reservation")
		return false
	}
	binding := signed.Body.Binding
	request.Binding = binding
	if site == handoff.SiteLwM2MWake {
		request.PreviousNonce = signed.Body.PreviousNonce
	}
	if signed.Body != request || binding.Activation.Tenant != tenant || binding.RequestID == "" {
		return false
	}
	start := time.Now()
	reservation, err := r.client.ReserveDispatch(ctx, signed)
	if err != nil {
		log.Debug().Err(err).Str("command", token).Msg("Could not reserve the LwM2M dispatch")
		r.readAttempt(ctx, binding)
		return false
	}
	if err := r.proofs.VerifyReservation(ctx, reservation, request); err != nil {
		log.Warn().Err(err).Str("command", token).Msg("Could not authenticate the LwM2M dispatch reservation")
		return false
	}
	a := reservation.Body.Attempt
	if a.Request != request || a.Holder != signed.Certificate.Producer || a.ReservationID == "" ||
		a.WinningNonce == "" || a.WinningNonce == request.PreviousNonce || a.DeviceToken != device ||
		a.Point != name || a.PayloadHash != sha256.Sum256(payload) || !admits(a.Admission.Result) {
		log.Warn().Str("command", token).Msg("LwM2M dispatch reservation does not match its command or holder")
		return false
	}
	deadline := start.Add(reservation.Body.Remaining)
	settle := func(outcome handoff.Outcome, sendHash handoff.Digest, evidence string) bool {
		settleCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), parkConfirmedTimeout)
		defer cancel()
		err := r.settle(settleCtx, handoff.Settlement{
			Attempt: a, SendHash: sendHash, Outcome: outcome, EvidenceHash: sha256.Sum256([]byte(evidence)),
		})
		if err != nil {
			log.Warn().Err(err).Str("reservation", a.ReservationID).Msg("LwM2M dispatch settlement is unresolved")
		}
		return err == nil
	}

	command, refusal := prepareCommand(name, payload)
	if refusal.Err != nil {
		// CD returns the row to the queue on this settlement and keeps its
		// nonce, so the failure answer still finds it. Without the answer the
		// same bad command would be reserved and refused until it expired.
		settle(handoff.DefinitiveNoSend, handoff.Digest{}, *refusal.Err)
		d.reportResult(tenant, device, token, a.WinningNonce, refusal)
		return true
	}
	conn, reach := d.conns.Lookup(tenant, device)
	if ctx.Err() != nil || !time.Now().Before(deadline) || reach != ReachLive || conn == nil {
		settle(handoff.DefinitiveNoSend, handoff.Digest{}, "CoAP start unavailable before begin")
		return false
	}
	nextMID := r.singleDatagram(conn)
	if nextMID == nil {
		settle(handoff.DefinitiveNoSend, handoff.Digest{}, "CoAP session cannot guarantee one datagram per exchange")
		return false
	}
	wire, err := prepareDatagrams(ctx, conn, command.requests, nextMID)
	defer wire.release(conn)
	if err != nil {
		settle(handoff.DefinitiveNoSend, handoff.Digest{}, err.Error())
		return false
	}
	begin, sendHash, err := r.proofs.SignBegin(ctx, handoff.Send{Attempts: []handoff.Attempt{a}, WireHash: wire.hash})
	current, reach := d.conns.Lookup(tenant, device)
	if err != nil || sendHash == (handoff.Digest{}) || begin.Body.WireHash != wire.hash ||
		len(begin.Body.Attempts) != 1 || begin.Body.Attempts[0] != a || begin.Certificate.Producer != a.Holder ||
		ctx.Err() != nil || !time.Now().Before(deadline) || reach != ReachLive || current != conn {
		settle(handoff.DefinitiveNoSend, handoff.Digest{}, "CoAP begin was never requested")
		return false
	}
	grant, err := r.client.BeginSend(ctx, begin)
	if err != nil || grant == nil {
		// A lost begin may have committed. Reading its state grants no send or compensation.
		r.readAttempt(ctx, binding)
		return false
	}

	answer := grant.Authorization()
	if err := r.proofs.VerifyAuthorization(ctx, answer, begin); err != nil || !answer.Body.Grants(sendHash, a.Holder) {
		// CD has committed the begin, so it still has to be settled. The right
		// is not consumed and nothing else can use it.
		log.Warn().Err(err).Str("reservation", a.ReservationID).Msg("Refused an LwM2M send authorization that does not answer this begin")
		settle(handoff.DefinitiveNoSend, sendHash, "CoAP send authorization refused by its holder")
		return false
	}

	// Closed by the first call, or by Consume returning without one, so no
	// second or late callback can reach the device.
	var closed atomic.Bool
	var res OpResult
	err = grant.Consume(func(startBy time.Time) error {
		if !closed.CompareAndSwap(false, true) {
			return errors.New("CoAP send authorization already consumed")
		}
		wire.startBefore = startBy
		if deadline.Before(startBy) {
			wire.startBefore = deadline
		}
		opCtx, cancel := context.WithTimeout(ctx, d.opTimeout)
		defer cancel()
		res = command.execute(opCtx, func(ctx context.Context, req coapRequest) (*pool.Message, error) {
			current, reach := d.conns.Lookup(tenant, device)
			if reach != ReachLive || current != conn {
				return nil, errors.New("CoAP session changed")
			}
			return wire.exchange(ctx, conn, req)
		})
		return wire.err
	})
	if closed.CompareAndSwap(false, true) {
		log.Debug().Err(err).Str("reservation", a.ReservationID).Msg("An LwM2M send authorization was refused before use")
	}

	switch {
	case wire.started == 0:
		settle(handoff.DefinitiveNoSend, sendHash, "CoAP exchange never started")
		return false
	case wire.answered != wire.started:
		settle(handoff.Indeterminate, sendHash, "CoAP exchange interrupted or unanswered")
	default:
		// The device answered every exchange that started and no other can
		// start, so nothing is outstanding, also when a device information
		// read stopped early.
		settle(handoff.ConfirmedHandoff, sendHash, "every started CoAP exchange was answered")
	}
	// The exchange is over either way, so the answer does not wait for the
	// receipt. After an eviction the result is an artifact and is not reported.
	if ctx.Err() == nil {
		d.reportResult(tenant, device, token, a.WinningNonce, res)
	}
	return true
}

// admits lists the results that let a command through. Anything else, an absent
// or later result included, does not.
func admits(result control.Outcome) bool {
	return result == control.OutcomeAdmitted || result == control.OutcomeManualOverHold
}

func (r *dispatchReservations) settle(ctx context.Context, receipt handoff.Settlement) error {
	signed, err := r.proofs.SignSettlement(ctx, receipt)
	if err != nil {
		return err
	}
	if signed.Body != receipt || signed.Certificate.Producer != receipt.Attempt.Holder {
		return errors.New("mismatched LwM2M settlement receipt")
	}
	if err := r.outbox.Save(ctx, signed); err != nil {
		return err
	}
	return r.replaySettlement(ctx, signed)
}

func (r *dispatchReservations) replaySettlement(ctx context.Context, signed handoff.Envelope[handoff.Settlement]) error {
	reply, err := r.client.SettleDispatch(ctx, signed)
	if err != nil {
		return err
	}
	a := signed.Body.Attempt
	if err := r.proofs.VerifyStatus(ctx, reply, a.Request.Binding); err != nil {
		return err
	}
	if reply.Body.Attempt != a || reply.Body.State != handoff.AttemptState(signed.Body.Outcome) ||
		reply.Body.Nonce != "" {
		return errors.New("command-delivery did not confirm the LwM2M settlement")
	}
	return r.outbox.Complete(ctx, signed)
}

// Read status after an unanswered RPC for diagnostics. Recovery cannot obtain
// or consume a send right from this result.
func (r *dispatchReservations) readAttempt(ctx context.Context, binding handoff.Binding) {
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), parkConfirmedTimeout)
	defer cancel()
	query, err := r.proofs.SignStatusQuery(readCtx, binding)
	if err != nil {
		return
	}
	status, err := r.client.GetDispatchAttempt(readCtx, query)
	if err == nil && r.proofs.VerifyStatus(readCtx, status, binding) == nil && status.Body.Attempt.Request.Binding == binding && status.Body.Nonce == "" {
		log.Debug().Str("reservation", status.Body.Attempt.ReservationID).Str("state", string(status.Body.State)).Msg("Read unresolved LwM2M dispatch attempt")
	}
}

type coapDatagrams struct {
	requests    []*pool.Message
	responses   []*pool.Message
	plan        []coapRequest
	hash        handoff.Digest
	startBefore time.Time
	started     int
	answered    int
	err         error
}

func prepareDatagrams(ctx context.Context, conn mux.Conn, plan []coapRequest, nextMID func() int32) (coapDatagrams, error) {
	w := coapDatagrams{plan: plan}
	// Hash the ordered, length-delimited CoAP datagrams before DTLS framing.
	h := sha256.New()
	for _, r := range plan {
		var req *pool.Message
		var err error
		switch r.method {
		case codes.GET:
			req, err = conn.NewGetRequest(ctx, r.path)
		case codes.PUT:
			req, err = conn.NewPutRequest(ctx, r.path, message.TextPlain, strings.NewReader(r.body))
		case codes.POST:
			req, err = conn.NewPostRequest(ctx, r.path, message.TextPlain, strings.NewReader(r.body))
		default:
			return w, errors.New("unsupported CoAP request method")
		}
		if err != nil {
			return w, err
		}
		w.requests = append(w.requests, req)
		// NON disables automatic CoAP retransmissions in go-coap. Do still
		// waits for the token-matched response, which may never arrive.
		req.SetType(message.NonConfirmable)
		req.SetMessageID(nextMID())
		encoded, err := req.MarshalWithEncoder(coder.DefaultCoder)
		if err != nil {
			return w, err
		}
		var length [4]byte
		binary.BigEndian.PutUint32(length[:], uint32(len(encoded)))
		_, _ = h.Write(length[:])
		_, _ = h.Write(encoded)
	}
	copy(w.hash[:], h.Sum(nil))
	return w, nil
}

func (w *coapDatagrams) exchange(ctx context.Context, conn mux.Conn, op coapRequest) (*pool.Message, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !time.Now().Before(w.startBefore) {
		return nil, errSendWindow
	}
	if w.err != nil || w.started >= len(w.requests) || w.plan[w.started] != op {
		return nil, errors.New("CoAP request does not match authorized datagram order")
	}
	req := w.requests[w.started]
	req.SetContext(ctx)
	w.started++
	resp, err := conn.Do(req)
	if resp != nil {
		w.responses = append(w.responses, resp)
		if err == nil {
			w.answered++
		}
	} else if err == nil {
		err = errors.New("CoAP exchange returned no response")
	}
	w.err = err
	return resp, err
}

func (w *coapDatagrams) release(conn mux.Conn) {
	for _, req := range w.requests {
		conn.ReleaseMessage(req)
	}
	for _, resp := range w.responses {
		conn.ReleaseMessage(resp)
	}
}
