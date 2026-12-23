// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package downlink

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/rs/zerolog/log"

	"github.com/devicechain-io/dc-microservice/cmddownlink"
	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-sparkplug-ingest/host"
)

// The production dispatcher is wired for SHADOW. The draft path needs the
// independently authenticated client, primary binding lookup and receipt
// outbox before it can be wired. The client verifies BeginSend's signed reply
// and retains identical signed SettleDispatch receipts for durable retry.
type dispatchHandoffs struct {
	client handoff.Reservations
	proofs dispatchProofs
}

type dispatchProofs interface {
	// Use a fresh request ID and the active binding. For wake, obtain the
	// authoritative previous nonce: PARKED rows can retain it and the legacy
	// drain listing carries no nonce. The live nonce comes from the delivery.
	reserve(context.Context, string, handoff.ReserveRequest) (handoff.Envelope[handoff.ReserveRequest], error)
	// Verify CD's signature and the command effect and payload digest against
	// what the adapter will execute. The shared codec owns digest encoding.
	verifyReservation(context.Context, handoff.Envelope[handoff.Reservation], string, []byte) error
	// The digest identifies the complete signed Send envelope for settlement.
	send(context.Context, handoff.Send) (handoff.Envelope[handoff.Send], handoff.Digest, error)
	// Verify the certificate, signature and window of CD's answer to this begin.
	verifyAuthorization(ctx context.Context, answer handoff.Envelope[handoff.Authorization], begin handoff.Envelope[handoff.Send]) error
	// settlement adds the evidence digest for the observed error and signs.
	settlement(context.Context, handoff.Settlement, error) (handoff.Envelope[handoff.Settlement], error)
	lookup(context.Context, handoff.Binding) (handoff.Envelope[handoff.Binding], error)
	verifyStatus(context.Context, handoff.Envelope[handoff.Status]) error
}

type dispatchAttempt struct {
	attempt     handoff.Attempt
	startBy     time.Time
	sendHash    handoff.Digest
	beginCalled bool
	answered    bool // CD answered the begin, so the attempt can be settled
	settled     bool
}

func (d *Dispatcher) dispatchAvailable(tenant string) bool {
	// CD checks the tenant's activation and route in the claim transaction.
	// A configured reservation path must never fall back to a legacy claim.
	if d.handoffs == nil {
		return true
	}
	if d.handoffs.client != nil && d.handoffs.proofs != nil {
		return true
	}
	log.Error().Str("tenant", tenant).Msg("Sparkplug dispatch requires the authenticated reservation client.")
	return false
}

func (d *Dispatcher) claimLive(ctx context.Context, j *job) (string, bool, error) {
	if d.handoffs != nil {
		if j.nonce == "" {
			return "", false, errors.New("live Sparkplug dispatch has no broker nonce")
		}
		return d.reserveHandoff(ctx, j, handoff.SiteSparkplugLive)
	}
	if !d.fenceClaims {
		return d.claimer.ClaimDispatch(ctx, j.tenant, j.token, j.nonce)
	}
	ref := cmddownlink.DispatchRef{Tenant: j.tenant, Token: j.token, PriorNonce: j.nonce}
	confirmed, err := cmddownlink.ConfirmOnce(ctx, d.claimer, ref)
	if err == cmddownlink.ErrDispatchLost {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	j.shadow = &shadowPermit{ctx: ctx, job: j, confirmed: confirmed}
	return confirmed.Nonce(), true, nil
}

func (d *Dispatcher) claimWake(ctx context.Context, j *job) (string, bool, error) {
	if d.handoffs != nil {
		return d.reserveHandoff(ctx, j, handoff.SiteSparkplugWake)
	}
	mark, won, err := d.claimer.Claim(ctx, j.tenant, j.token)
	if !d.fenceClaims || err != nil || !won {
		return mark, won, err
	}
	// The listing has no prior nonce. Rotate the mark through the same
	// tenant-fenced confirmation as live, including if CD closed meanwhile.
	j.nonce = mark
	return d.claimLive(ctx, j)
}

// The awaiting record supplies the Sparkplug publish deadline.
type shadowPermit struct {
	ctx       context.Context
	job       *job
	confirmed *cmddownlink.ConfirmedDispatch
	startBy   time.Time
}

func (p *shadowPermit) Consume(send func(time.Time) error) error {
	outcome, err := p.confirmed.Send(p.ctx, func(context.Context) (handoff.Outcome, error) {
		if p.job.nonce != p.confirmed.Nonce() || p.startBy.IsZero() {
			return handoff.DefinitiveNoSend, host.ErrCommandAuthorization
		}
		if !p.job.stillLocated() {
			return handoff.DefinitiveNoSend, host.ErrSessionDown
		}
		// The host classifies the MQTT result.
		return handoff.Indeterminate, send(p.startBy)
	})
	if outcome == handoff.DefinitiveNoSend && err != nil && err == p.ctx.Err() {
		return host.ErrTermEnded
	}
	return err
}

func (j *job) stillLocated() bool {
	target, ok := j.src.Locate(j.device)
	return ok && target == j.target
}

func (d *Dispatcher) reserveHandoff(ctx context.Context, j *job, site handoff.Site) (string, bool, error) {
	h := d.handoffs
	req := handoff.ReserveRequest{CommandToken: j.token, PreviousNonce: j.nonce, Transport: handoff.Sparkplug, Site: site}
	signed, err := h.proofs.reserve(ctx, j.tenant, req)
	if err != nil {
		return "", false, err
	}
	if site == handoff.SiteSparkplugWake {
		req.PreviousNonce = signed.Body.PreviousNonce
	}
	req.Binding = signed.Body.Binding
	if signed.Body != req || req.Binding.Activation.Tenant != j.tenant || req.Binding.RequestID == "" {
		return "", false, errors.New("Sparkplug reservation request binding mismatch")
	}
	started := time.Now()
	reply, err := h.client.ReserveDispatch(ctx, signed)
	if err != nil {
		h.inspect(req.Binding, err)
		return "", false, err
	}
	if err := h.proofs.verifyReservation(ctx, reply, j.name, j.payload); err != nil {
		return "", false, err
	}
	a := reply.Body.Attempt
	if a.Request != req || a.Holder != signed.Certificate.Producer || a.ReservationID == "" ||
		a.DeviceToken != j.device || !admits(a.Admission.Result) ||
		a.WinningNonce == "" || a.WinningNonce == req.PreviousNonce {
		return "", false, errors.New("Sparkplug reservation does not match the command or holder")
	}
	// Anchor the conservative CD interval before the RPC so network and KV
	// time both spend budget. SendOnce independently enforces the begin budget.
	j.handoff = &dispatchAttempt{attempt: a, startBy: started.Add(reply.Body.Remaining)}
	return a.WinningNonce, true, nil
}

func (d *Dispatcher) beginHandoff(ctx context.Context, j *job, w host.CommandWire) (handoff.SendOnce, error) {
	a := j.handoff
	if a.beginCalled {
		return nil, host.ErrCommandAuthorization
	}
	ctx, cancel := context.WithDeadline(ctx, a.startBy)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	// A token can be remapped while the awaiting record is being written.
	if !j.stillLocated() {
		return nil, host.ErrSessionDown
	}
	digest, err := hex.DecodeString(w.SHA256)
	if err != nil || len(digest) != sha256.Size {
		return nil, errors.New("invalid Sparkplug wire digest")
	}
	h := d.handoffs
	signed, hash, err := h.proofs.send(ctx, handoff.Send{Attempts: []handoff.Attempt{a.attempt}, WireHash: handoff.Digest(digest)})
	if err != nil {
		return nil, err
	}
	if len(signed.Body.Attempts) != 1 || signed.Body.Attempts[0] != a.attempt || signed.Body.WireHash != handoff.Digest(digest) || hash == (handoff.Digest{}) {
		return nil, errors.New("signed Sparkplug send does not match the attempt or wire digest")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	a.beginCalled, a.sendHash = true, hash
	permit, err := h.client.BeginSend(ctx, signed)
	if err != nil || permit == nil {
		return nil, errors.Join(host.ErrCommandAuthorization, err)
	}
	a.answered = true
	answer := permit.Authorization()
	if err := h.proofs.verifyAuthorization(ctx, answer, signed); err != nil || !answer.Body.Grants(hash, a.attempt.Holder) {
		// CD has committed the begin, so finishHandoff still settles it. The
		// right is not consumed and nothing else can use it.
		return nil, errors.Join(host.ErrCommandAuthorization, err)
	}
	return sparkplugPermit{SendOnce: permit, startBy: a.startBy, job: j}, nil
}

type sparkplugPermit struct {
	handoff.SendOnce
	startBy time.Time
	job     *job
}

func (p sparkplugPermit) Consume(send func(startBy time.Time) error) error {
	return p.SendOnce.Consume(func(startBy time.Time) error {
		if !p.job.stillLocated() {
			return host.ErrSessionDown
		}
		if p.startBy.Before(startBy) {
			startBy = p.startBy
		}
		return send(startBy)
	})
}

// settleUnsent reports that this reservation sent nothing. CD then returns the
// row itself, so no other hand-back may follow: a park could re-arm the command
// outside the reservation. A refusal is still answered by the caller, because a
// settled command without an answer would be reserved again until it expired.
func (d *Dispatcher) settleUnsent(j *job, cause error) {
	if j.handoff.settled {
		return
	}
	j.handoff.settled = true
	d.report(j, handoff.DefinitiveNoSend, cause)
}

// finishHandoff settles a send. It returns false when the command needs nothing
// more, and true when nothing was sent and the caller still has to dispose of it.
func (d *Dispatcher) finishHandoff(j *job, wireErr error) bool {
	a := j.handoff
	if !a.answered && (a.beginCalled || wireErr == nil) {
		// A lost begin reply gives us no capability, but CD may already count
		// this attempt as in flight. Inspect the exact request without settling it.
		j.parkedBack, j.retry = true, true
		d.handoffs.inspect(a.attempt.Request.Binding, wireErr)
		return false
	}
	var unknown *host.PublishIndeterminateError
	outcome := handoff.ConfirmedHandoff
	switch {
	case errors.As(wireErr, &unknown):
		outcome = handoff.Indeterminate
		d.count(ResultPublishFailed)
	case wireErr != nil:
		d.settleUnsent(j, wireErr)
		return true
	default:
		d.count(ResultPublished)
	}
	// The command is out, or may be. Its fate no longer depends on the receipt.
	d.watch(j)
	a.settled = true
	d.report(j, outcome, wireErr)
	j.settle(d)
	return false
}

func (d *Dispatcher) report(j *job, outcome handoff.Outcome, cause error) {
	a := j.handoff
	err := d.handoffs.settle(handoff.Settlement{Attempt: a.attempt, SendHash: a.sendHash, Outcome: outcome}, cause)
	if err != nil {
		d.handoffs.inspect(a.attempt.Request.Binding, err)
	}
}

// admits lists the results that let a command through. Anything else, an absent
// or later result included, does not.
func admits(result control.Outcome) bool {
	return result == control.OutcomeAdmitted || result == control.OutcomeManualOverHold
}

func (h *dispatchHandoffs) settle(s handoff.Settlement, wireErr error) error {
	ctx, cancel := context.WithTimeout(context.Background(), bgTimeout)
	defer cancel()
	signed, err := h.proofs.settlement(ctx, s, wireErr)
	if err != nil {
		return err
	}
	// The proof adds only the evidence digest.
	s.EvidenceHash = signed.Body.EvidenceHash
	if signed.Body != s || !s.Valid() {
		return errors.New("signed Sparkplug settlement does not match the observation")
	}
	reply, err := h.client.SettleDispatch(ctx, signed)
	if err != nil {
		return err
	}
	if err := h.proofs.verifyStatus(ctx, reply); err != nil {
		return err
	}
	if reply.Body.Attempt != s.Attempt || reply.Body.State != handoff.AttemptState(s.Outcome) || reply.Body.Nonce != "" {
		return fmt.Errorf("Sparkplug settlement receipt does not match the attempt and %s outcome", s.Outcome)
	}
	return nil
}

func (h *dispatchHandoffs) inspect(binding handoff.Binding, cause error) {
	ctx, cancel := context.WithTimeout(context.Background(), bgTimeout)
	defer cancel()
	event := log.Warn().Err(cause).Str("tenant", binding.Activation.Tenant).Str("request", binding.RequestID)
	signed, err := h.proofs.lookup(ctx, binding)
	if err == nil {
		var status handoff.Envelope[handoff.Status]
		status, err = h.client.GetDispatchAttempt(ctx, signed)
		if err == nil {
			err = h.proofs.verifyStatus(ctx, status)
			if err == nil && status.Body.Attempt.Request.Binding == binding && status.Body.Nonce == "" {
				event = event.Str("state", string(status.Body.State))
			}
		}
	}
	event.AnErr("lookupError", err).Msg("Checking Sparkplug dispatch after an inconclusive operation.")
}
