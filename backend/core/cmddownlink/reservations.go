// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package cmddownlink

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/devicechain-io/dc-microservice/handoff"
)

// ReservationProofs is the workload signing and verification boundary. The
// verifier authenticates CD's operation-specific receipts and their producer,
// audience, binding and intended holder. SignBegin also returns the canonical
// digest of the complete signed envelope used in settlement.
type ReservationProofs interface {
	SignReserve(context.Context, handoff.ReserveRequest) (handoff.Envelope[handoff.ReserveRequest], error)
	// VerifyReservation gets the signed request, so it can check which request
	// the reservation answers.
	VerifyReservation(context.Context, handoff.Envelope[handoff.Reservation], handoff.Envelope[handoff.ReserveRequest]) error
	SignBegin(context.Context, handoff.Send) (handoff.Envelope[handoff.Send], handoff.Digest, error)
	// VerifyAuthorization authenticates CD's answer to this signed begin.
	VerifyAuthorization(context.Context, handoff.Envelope[handoff.Authorization], handoff.Envelope[handoff.Send]) error
	SignSettlement(context.Context, handoff.Settlement) (handoff.Envelope[handoff.Settlement], error)
	SignStatusQuery(context.Context, handoff.Binding) (handoff.Envelope[handoff.Binding], error)
	VerifyStatus(context.Context, handoff.Envelope[handoff.Status], handoff.Binding) error
}

// SettlementOutbox persists the exact signed receipt before delivery to CD.
// Complete removes only that receipt after CD confirms its durable decision.
// An unanswered request leaves the receipt available for ReplaySettlement.
type SettlementOutbox interface {
	Save(context.Context, handoff.Envelope[handoff.Settlement]) error
	Complete(context.Context, handoff.Envelope[handoff.Settlement]) error
}

// ReservationClient takes a local or remote CD Reservations implementation.
// Its RPC transport must issue BeginSend once per call. Send authenticates the
// Authorization itself. This client never reports Rejected: a broker that
// refuses a command produces no failure answer for it to wait for. Legacy Claim and ClaimDispatch are
// separate SHADOW entry points.
type ReservationClient struct {
	reservations handoff.Reservations
	proofs       ReservationProofs
	outbox       SettlementOutbox
}

func NewReservationClient(reservations handoff.Reservations, proofs ReservationProofs, outbox SettlementOutbox) (*ReservationClient, error) {
	if reservations == nil || proofs == nil || outbox == nil {
		return nil, errors.New("cmddownlink: dispatch reservation client requires CD, workload proofs and a settlement outbox")
	}
	return &ReservationClient{reservations: reservations, proofs: proofs, outbox: outbox}, nil
}

// Publication can only carry a nonzero result from the one-shot transport
// callback. Signing a caller-supplied settlement produces no such observation.
type Publication struct{ result handoff.Settlement }

func (p Publication) Result() handoff.Settlement { return p.result }

// ReservedDispatch holds a verified reservation and the sender's monotonic
// start deadline. Once a begin or cancellation is attempted, recovery only
// reads status or replays the original settlement.
type ReservedDispatch struct {
	client   *ReservationClient
	attempt  handoff.Attempt
	deadline time.Time
	used     atomic.Bool
}

func (r *ReservedDispatch) Attempt() handoff.Attempt { return r.attempt }

func (c *ReservationClient) Reserve(ctx context.Context, request handoff.ReserveRequest) (*ReservedDispatch, error) {
	if request.Binding.RequestID == "" {
		return nil, errors.New("cmddownlink: dispatch reservation has no request identity")
	}
	signed, err := c.proofs.SignReserve(ctx, request)
	if err != nil {
		return nil, err
	}
	started := time.Now()
	reply, err := c.reservations.ReserveDispatch(ctx, signed)
	if err != nil {
		return nil, err
	}
	if err := c.proofs.VerifyReservation(ctx, reply, signed); err != nil {
		return nil, err
	}
	attempt := reply.Body.Attempt
	if attempt.Request != request || attempt.Holder != signed.Certificate.Producer ||
		attempt.Holder == (handoff.Producer{}) || reply.Body.Remaining <= 0 ||
		attempt.ReservationID == "" || attempt.ReservationID == request.Binding.RequestID || attempt.WinningNonce == "" || attempt.WinningNonce == request.PreviousNonce {
		return nil, errors.New("cmddownlink: CD returned a mismatched reservation")
	}
	// Count the whole round trip against the budget CD returned.
	return &ReservedDispatch{client: c, attempt: attempt, deadline: started.Add(reply.Body.Remaining)}, nil
}

// Cancel records definitive pre-begin cancellation against this exact attempt.
func (r *ReservedDispatch) Cancel(ctx context.Context) error {
	if !r.used.CompareAndSwap(false, true) {
		return errors.New("cmddownlink: dispatch reservation already used")
	}
	return r.cancelBeforeBegin(ctx)
}

func (r *ReservedDispatch) cancelBeforeBegin(ctx context.Context) error {
	return r.client.settle(ctx, handoff.Settlement{
		Attempt: r.attempt, Outcome: handoff.DefinitiveNoSend,
		EvidenceHash: sha256.Sum256([]byte("dispatch cancelled locally before begin")),
	})
}

// Send begins once, consumes its verified authorization and records the
// transport observation. A begin error gives no authority to send or cancel.
// The callback must run synchronously and must issue at most one send, and it
// must not start that send at or after the instant it is given.
func (r *ReservedDispatch) Send(ctx context.Context, wireHash handoff.Digest,
	publish func(startBy time.Time) (handoff.Outcome, handoff.Digest, error)) error {
	if !r.used.CompareAndSwap(false, true) {
		return errors.New("cmddownlink: dispatch reservation already used")
	}
	if !time.Now().Before(r.deadline) {
		return errors.Join(errors.New("cmddownlink: dispatch reservation start budget exhausted"), r.cancelBeforeBegin(ctx))
	}
	if wireHash == (handoff.Digest{}) || publish == nil {
		return errors.Join(errors.New("cmddownlink: missing dispatch wire identity"), r.cancelBeforeBegin(ctx))
	}
	request := handoff.Send{Attempts: []handoff.Attempt{r.attempt}, WireHash: wireHash}
	signed, sendHash, err := r.client.proofs.SignBegin(ctx, request)
	if err != nil {
		return errors.Join(err, r.cancelBeforeBegin(ctx))
	}
	if sendHash == (handoff.Digest{}) {
		return errors.Join(errors.New("cmddownlink: missing signed begin digest"), r.cancelBeforeBegin(ctx))
	}
	if !time.Now().Before(r.deadline) {
		return errors.Join(errors.New("cmddownlink: dispatch reservation start budget exhausted"), r.cancelBeforeBegin(ctx))
	}
	grant, err := r.client.reservations.BeginSend(ctx, signed)
	if err != nil {
		return fmt.Errorf("cmddownlink: dispatch begin did not grant a send: %w", err)
	}
	if grant == nil {
		return errors.New("cmddownlink: dispatch begin returned no authorization")
	}

	auth := grant.Authorization()
	err = r.client.proofs.VerifyAuthorization(ctx, auth, signed)
	if err == nil && !auth.Body.Grants(sendHash, r.attempt.Holder) {
		err = errors.New("cmddownlink: dispatch authorization answers another begin")
	}
	if err != nil {
		// The right is unused and stays unused: it is a local of this call, which
		// returns below, so nothing can consume it later. This boot can therefore
		// record "never sent", and CD moves the attempt off IN_FLIGHT, after which
		// its store refuses the right as well.
		report := handoff.Settlement{
			Attempt: r.attempt, SendHash: sendHash, Outcome: handoff.DefinitiveNoSend,
			EvidenceHash: sha256.Sum256([]byte("dispatch authorization refused before use")),
		}
		r.client.observe(report)
		return errors.Join(err, r.client.settle(ctx, report))
	}

	// idle becomes publishing for the one send, or closed if Consume returned
	// without one. Closed also stops a late callback, so "never sent" holds.
	const idle, publishing, closed = 0, 1, 2
	var phase atomic.Int32
	report := handoff.Settlement{Attempt: r.attempt, SendHash: sendHash}
	err = grant.Consume(func(startBy time.Time) error {
		if r.deadline.Before(startBy) {
			startBy = r.deadline
		}
		if !time.Now().Before(startBy) {
			return errors.New("cmddownlink: dispatch authorization expired")
		}
		if !phase.CompareAndSwap(idle, publishing) {
			return errors.New("cmddownlink: dispatch authorization already consumed")
		}
		if o, ok := r.client.proofs.(interface{ PublicationStarted(handoff.Attempt) }); ok {
			o.PublicationStarted(r.attempt)
		}
		// A panic leaves nothing known. Say so, or the attempt stays marked
		// running and this boot could never settle it, even as Indeterminate.
		returned := false
		defer func() {
			if !returned {
				r.client.observe(handoff.Settlement{Attempt: r.attempt, SendHash: sendHash,
					Outcome: handoff.Indeterminate, EvidenceHash: sha256.Sum256([]byte("dispatch publish panicked"))})
			}
		}()
		var err error
		report.Outcome, report.EvidenceHash, err = publish(startBy)
		returned = true
		if err != nil && report.Outcome == handoff.ConfirmedHandoff {
			report.Outcome = handoff.Indeterminate // a failed send confirms nothing
		}
		r.client.observe(report)
		return err
	})
	if phase.CompareAndSwap(idle, closed) {
		// Begin was granted and the right is spent or refused, yet nothing was
		// published and nothing can be: a hold sealed the gate, the device or
		// coverage changed, or the budget ran out. Only this boot knows that, so
		// it records it here, from the same place that closes the phase.
		report.Outcome = handoff.DefinitiveNoSend
		report.EvidenceHash = sha256.Sum256([]byte("dispatch authorization never reached the transport"))
		r.client.observe(report)
	}
	if report.EvidenceHash == (handoff.Digest{}) ||
		(report.Outcome != handoff.ConfirmedHandoff && report.Outcome != handoff.DefinitiveNoSend) {
		report.Outcome = handoff.Indeterminate
	}
	if report.EvidenceHash == (handoff.Digest{}) {
		report.EvidenceHash = sha256.Sum256([]byte("no definitive dispatch observation"))
	}
	if report.Outcome != handoff.ConfirmedHandoff && err == nil {
		err = fmt.Errorf("cmddownlink: dispatch outcome %s", report.Outcome)
	}
	settleErr := r.client.settle(ctx, report)
	return errors.Join(err, settleErr)
}

// observe tells proofs that can use it what this boot's transport did.
func (c *ReservationClient) observe(s handoff.Settlement) {
	if o, ok := c.proofs.(interface{ RecordPublication(Publication) }); ok {
		o.RecordPublication(Publication{s})
	}
}

// GetAttempt is a recovery read. The result carries no authorization.
func (c *ReservationClient) GetAttempt(ctx context.Context, binding handoff.Binding) (handoff.Status, error) {
	if binding.RequestID == "" {
		return handoff.Status{}, errors.New("cmddownlink: dispatch status has no request identity")
	}
	query, err := c.proofs.SignStatusQuery(ctx, binding)
	if err != nil {
		return handoff.Status{}, err
	}
	reply, err := c.reservations.GetDispatchAttempt(ctx, query)
	if err != nil {
		return handoff.Status{}, err
	}
	if err := c.proofs.VerifyStatus(ctx, reply, binding); err != nil {
		return handoff.Status{}, err
	}
	if reply.Body.Nonce != "" || reply.Body.Attempt.Request.Binding != binding || reply.Body.Attempt.Holder != query.Certificate.Producer {
		return handoff.Status{}, errors.New("cmddownlink: CD returned a mismatched dispatch status")
	}
	return reply.Body, nil
}

const settleTimeout = 5 * time.Second

// settle records what already happened, so the caller's cancellation must not
// lose it: an unrecorded outcome would hold the tenant's gate with no receipt.
func (c *ReservationClient) settle(ctx context.Context, settlement handoff.Settlement) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), settleTimeout)
	defer cancel()
	signed, err := c.proofs.SignSettlement(ctx, settlement)
	if err != nil {
		return err
	}
	if err := c.outbox.Save(ctx, signed); err != nil {
		return err
	}
	return c.ReplaySettlement(ctx, signed)
}

// ReplaySettlement sends the exact signed receipt from the durable outbox.
// It never begins a dispatch or regenerates a receipt.
func (c *ReservationClient) ReplaySettlement(ctx context.Context, signed handoff.Envelope[handoff.Settlement]) error {
	if !signed.Body.Valid() {
		return fmt.Errorf("cmddownlink: %q is not a dispatch settlement", signed.Body.Outcome)
	}
	reply, err := c.reservations.SettleDispatch(ctx, signed)
	if err != nil {
		return err
	}
	attempt := signed.Body.Attempt
	if err := c.proofs.VerifyStatus(ctx, reply, attempt.Request.Binding); err != nil {
		return err
	}
	if reply.Body.Nonce != "" || reply.Body.Attempt != attempt || !settlementStands(signed.Body.Outcome, reply.Body.State) {
		return errors.New("cmddownlink: CD did not confirm the dispatch settlement")
	}
	return c.outbox.Complete(ctx, signed)
}

// settlementStands reports that CD's state keeps this outcome. An UNKNOWN receipt
// can be answered after reconciliation has already proved what happened.
func settlementStands(outcome handoff.Outcome, state handoff.AttemptState) bool {
	return state == handoff.AttemptState(outcome) ||
		outcome == handoff.Indeterminate && (state == handoff.NotSent || state == handoff.HandedOff)
}
