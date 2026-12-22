// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package lpwan

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/rs/zerolog/log"

	"github.com/devicechain-io/dc-microservice/cmddownlink"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/handoff"

	"github.com/devicechain-io/dc-outbound-connectors/connectorspec"
)

// reservationProofs is supplied by the certified transport client. Reserve
// fills the current authoritative binding and request UUID for this candidate.
// Begin returns the canonical hash of the signed envelope for settlement.
type reservationProofs interface {
	Reserve(context.Context, handoff.ReserveRequest) (handoff.Envelope[handoff.ReserveRequest], error)
	Begin(context.Context, handoff.Send) (handoff.Envelope[handoff.Send], handoff.Digest, error)
	// VerifyAuthorization checks the certificate, signature and window of CD's
	// answer to this signed begin.
	VerifyAuthorization(ctx context.Context, answer handoff.Envelope[handoff.Authorization], begin handoff.Envelope[handoff.Send]) error
	Settle(context.Context, handoff.Settlement) (handoff.Envelope[handoff.Settlement], error)
	Lookup(context.Context, handoff.Binding) (handoff.Envelope[handoff.Binding], error)
}

type reservationDispatch struct {
	// The authenticated client verifies every CD reply and owns durable replay
	// of identical settlement envelopes across RPC failures.
	client handoff.Reservations
	proofs reservationProofs
}

var errEnqueueExpired = errors.New("the command expired before it could be sent")

// errSendForgone is a live command whose send right ran out, or was cancelled,
// before any request started. It is settled NOT_SENT and the command itself is
// not answered.
var errSendForgone = errors.New("the enqueue was not started within its authorization")

// enqueueReserved returns the enqueue outcome only after CD has recorded the
// settlement. A protocol error leaves the command for recovery, never for a
// legacy claim or another network-server request under the same grant.
func (a *Adapter) enqueueReserved(ctx context.Context, j *job, target connectorspec.LoRaWANDownlinkTarget, ident string, params Params) (queueID string, sendErr, protocolErr error) {
	// This draft can settle HANDED_OFF at queue acceptance. It neither
	// records the external grant nor proves the server's queue has drained.
	// Never substitute it for a fenced confirmation, even on redelivery.
	if a.fenceCommands {
		return "", nil, errors.New("lpwan: unqualified reservation dispatch")
	}
	d := a.reservations
	preparer, ok := a.sender.(enqueuePreparer)
	if !ok || d.client == nil || d.proofs == nil || j.nonce == "" {
		return "", nil, errors.New("lpwan: reservation dispatch is missing a client, request preparer or dispatch nonce")
	}
	request, err := preparer.prepareEnqueue(ctx, target, ident, params, j.expires)
	if err != nil {
		return "", err, nil
	}
	wireHash, err := request.prepareOneShot()
	if err != nil {
		return "", nil, fmt.Errorf("prepare guarded enqueue: %w", err)
	}

	candidate := handoff.ReserveRequest{
		Binding:      handoff.Binding{Activation: control.PolicyStamp{Tenant: j.tenant}},
		CommandToken: j.token, PreviousNonce: j.nonce, Transport: handoff.LPWAN, Site: handoff.SiteLPWAN,
	}
	reserve, err := d.proofs.Reserve(ctx, candidate)
	if err != nil {
		return "", nil, err
	}
	binding := reserve.Body.Binding
	candidate.Binding = binding
	if reserve.Body != candidate || binding.Activation.Tenant != j.tenant || binding.RequestID == "" {
		return "", nil, errors.New("lpwan: reserve proof changed the candidate or omitted its binding")
	}
	reserveStarted := a.opts.Now()
	reply, err := d.client.ReserveDispatch(ctx, reserve)
	if err != nil {
		d.observe(ctx, binding, a.opts.SendTimeout)
		return "", nil, err
	}
	attempt := reply.Body.Attempt
	if attempt.Request != reserve.Body || attempt.Holder != reserve.Certificate.Producer ||
		attempt.DeviceToken != j.device || attempt.ReservationID == "" || attempt.StartBefore.IsZero() ||
		!admits(attempt.Admission.Result) ||
		attempt.WinningNonce == "" || attempt.WinningNonce == j.nonce {
		return "", nil, errors.New("lpwan: CD returned a mismatched reservation")
	}
	j.nonce = attempt.WinningNonce

	settlement := handoff.Settlement{Attempt: attempt}
	startBefore := reserveStarted.Add(reply.Body.Remaining)
	switch {
	case a.expired(j) || !a.opts.Now().Before(startBefore):
		// No begin was attempted. CD still verifies the exact reservation
		// before accepting cancellation or refunding anything.
		sendErr = a.notStarted(j)
	default:
		send := handoff.Send{Attempts: []handoff.Attempt{attempt}, WireHash: wireHash}
		begin, sendHash, err := d.proofs.Begin(ctx, send)
		if err != nil {
			return "", nil, err
		}
		if len(begin.Body.Attempts) != 1 || begin.Body.Attempts[0] != attempt || begin.Body.WireHash != wireHash ||
			sendHash == (handoff.Digest{}) {
			return "", nil, errors.New("lpwan: begin proof changed the prepared send")
		}
		if a.expired(j) || !a.opts.Now().Before(startBefore) {
			sendErr = a.notStarted(j)
			break
		}
		once, err := d.client.BeginSend(ctx, begin)
		if err != nil {
			d.observe(ctx, binding, a.opts.SendTimeout)
			return "", nil, err
		}
		if once == nil {
			return "", nil, errors.New("lpwan: CD returned no fresh send authorization")
		}
		settlement.SendHash = sendHash
		answer := once.Authorization()
		if err := d.proofs.VerifyAuthorization(ctx, answer, begin); err != nil || !answer.Body.Grants(sendHash, attempt.Holder) {
			// CD has committed the begin, so it still has to be settled. The right
			// is not consumed and nothing else can use it.
			log.Warn().Err(err).Str("reservation", attempt.ReservationID).
				Msg("Refused an LPWAN send authorization that does not answer this begin.")
			sendErr = a.notStarted(j)
			break
		}
		// Closed by the first call, or by Consume returning without one, so no
		// second or late callback can reach the network server.
		var closed atomic.Bool
		err = once.Consume(func(startBy time.Time) error {
			if !closed.CompareAndSwap(false, true) {
				return errors.New("lpwan: send authorization already used")
			}
			now, wall := a.opts.Now(), time.Now()
			budget := min(startBy.Sub(now), startBefore.Sub(now))
			timeout := a.opts.SendTimeout
			if !j.expires.IsZero() {
				commandRemaining := j.expires.Sub(now)
				budget = min(budget, commandRemaining)
				timeout = min(timeout, commandRemaining)
			}
			if budget <= 0 || ctx.Err() != nil {
				sendErr = a.notStarted(j)
				return sendErr
			}
			// Once the request starts, the enqueue still owns its ordinary
			// response timeout. The authorization budget only bounds starts,
			// and the request checks it again when its connection is up.
			sendCtx, cancel := context.WithTimeout(ctx, timeout)
			defer cancel()
			queueID, sendErr = request.send(sendCtx, true, wall.Add(budget))
			return sendErr
		})
		if closed.CompareAndSwap(false, true) {
			// This process held the only right, never used it and now cannot.
			// Left unsettled, the attempt would hold the tenant's gate shut.
			log.Debug().Err(err).Str("reservation", attempt.ReservationID).
				Msg("An LPWAN send authorization was refused before use.")
			sendErr = a.notStarted(j)
		}
	}

	settlement.Outcome, settlement.Rejected, settlement.EvidenceHash = enqueueObservation(queueID, sendErr)
	settleCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), a.opts.SendTimeout)
	defer cancel()
	if err := d.settle(settleCtx, settlement); err != nil {
		d.observe(ctx, binding, a.opts.SendTimeout)
		return "", nil, err
	}
	return queueID, sendErr, nil
}

// notStarted says why nothing was sent: only an expired command is finished.
func (a *Adapter) notStarted(j *job) error {
	if a.expired(j) {
		return errEnqueueExpired
	}
	return errSendForgone
}

// admits lists the results that let a command through. Anything else, an absent
// or later result included, does not.
func admits(result control.Outcome) bool {
	return result == control.OutcomeAdmitted || result == control.OutcomeManualOverHold
}

// enqueueObservation classifies one enqueue for CD. The second result is true
// only when the network server itself refused the downlink. CD then leaves the
// command for its failure answer instead of returning it to the queue.
func enqueueObservation(queueID string, err error) (handoff.Outcome, bool, handoff.Digest) {
	if err == nil {
		return handoff.ConfirmedHandoff, false, sha256.Sum256([]byte(queueID))
	}
	var se *SendError
	if errors.Is(err, errEnqueueExpired) || errors.Is(err, errSendForgone) || (errors.As(err, &se) && se.Reach == cmddownlink.ReachUnsent) {
		return handoff.DefinitiveNoSend, se != nil && se.Rejected, sha256.Sum256([]byte(err.Error()))
	}
	if se != nil {
		return handoff.Indeterminate, false, sha256.Sum256([]byte(se.Text))
	}
	return handoff.Indeterminate, false, sha256.Sum256([]byte("unclassified enqueue error"))
}

func (d *reservationDispatch) settle(ctx context.Context, settlement handoff.Settlement) error {
	proof, err := d.proofs.Settle(ctx, settlement)
	if err != nil {
		return err
	}
	if proof.Body != settlement {
		return errors.New("lpwan: settlement proof changed the enqueue observation")
	}
	reply, err := d.client.SettleDispatch(ctx, proof)
	if err != nil {
		return err
	}
	if reply.Body.Attempt != settlement.Attempt || reply.Body.State != handoff.AttemptState(settlement.Outcome) ||
		reply.Body.Nonce != "" {
		return errors.New("lpwan: CD returned a mismatched settlement")
	}
	return nil
}

// observe is diagnostic only. Even RESERVED does not authorize an enqueue.
func (d *reservationDispatch) observe(ctx context.Context, binding handoff.Binding, timeout time.Duration) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), timeout)
	defer cancel()
	query, err := d.proofs.Lookup(ctx, binding)
	if err != nil || query.Body != binding {
		return
	}
	reply, err := d.client.GetDispatchAttempt(ctx, query)
	if err == nil && reply.Body.Attempt.Request.Binding == binding && reply.Body.Nonce == "" {
		log.Debug().Str("reservation", reply.Body.Attempt.ReservationID).Str("state", string(reply.Body.State)).
			Msg("Read LPWAN dispatch attempt after an uncertain reservation RPC.")
	}
}
