// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sync/atomic"
	"time"

	"github.com/google/uuid"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/core"
	gql "github.com/devicechain-io/dc-microservice/graphql"
	"github.com/devicechain-io/dc-microservice/handoff"
)

// PullHandoffProofs is the holder's authenticated signing and verification seam.
// VerifyReservation checks the exact request, holder, CD receipt and candidate
// payload digest, including the clock uncertainty in the returned start budget.
// SignBegin returns the digest of the signed Send. SignSettlement binds the
// observed I/O evidence to EvidenceHash before signing.
type PullHandoffProofs interface {
	SignReserve(context.Context, handoff.ReserveRequest) (handoff.Envelope[handoff.ReserveRequest], error)
	VerifyReservation(context.Context, handoff.Envelope[handoff.ReserveRequest], handoff.Envelope[handoff.Reservation], []byte) error
	SignBegin(context.Context, handoff.Send) (handoff.Envelope[handoff.Send], handoff.Digest, error)
	// VerifyAuthorization authenticates CD's answer to this signed begin.
	VerifyAuthorization(context.Context, handoff.Envelope[handoff.Authorization], handoff.Envelope[handoff.Send]) error
	SignSettlement(context.Context, handoff.Settlement, PullHandoffEvidence) (handoff.Envelope[handoff.Settlement], error)
	SignLookup(context.Context, handoff.Binding) (handoff.Envelope[handoff.Binding], error)
	// VerifyStatus authenticates CD's reply for exactly this binding.
	VerifyStatus(context.Context, handoff.Envelope[handoff.Status], handoff.Binding) error
}

// PullHandoffEvidence records the local HTTP observation for the signed receipt.
type PullHandoffEvidence struct {
	WriteStarted bool
	Written      int
	Size         int
	Flushed      bool
}

// PullSettlementOutbox stores the exact signed receipt before its first send.
// Its worker retries the identical envelope until CD confirms persistence.
// Complete removes one receipt, only after a verified reply confirmed it.
type PullSettlementOutbox interface {
	Put(context.Context, handoff.Envelope[handoff.Settlement]) error
	Complete(context.Context, handoff.Envelope[handoff.Settlement]) error
}

type PullHandoffClient struct {
	Reservations handoff.Reservations
	Proofs       PullHandoffProofs
	Outbox       PullSettlementOutbox
	Binding      handoff.Binding
}

type reservedPull struct {
	attempt  handoff.Attempt
	deadline time.Time // sender's monotonic clock
}

// ServeReservedPull is the draft holder-side path for an authenticated pull.
// Its caller must prove the device and provide the current authenticated CD
// binding. It is unwired while signing, gate storage and transport RPCs are
// built. The legacy pull continues to serve SHADOW. A true return means a
// response write started and the caller must never write a replacement.
func (api *Api) ServeReservedPull(ctx context.Context, w http.ResponseWriter, device string, limit int,
	client PullHandoffClient,
) (bool, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || core.IsSystemContext(ctx) || device == "" || tenant != client.Binding.Activation.Tenant ||
		client.Reservations == nil || client.Proofs == nil || client.Outbox == nil {
		return false, errors.New("HTTP pull handoff prerequisites are unavailable")
	}
	// Require a writer that reports flush errors. http.Flusher alone can't
	// confirm handoff. A wrapper must preserve exact bytes and expose this.
	if _, ok := w.(interface{ FlushError() error }); !ok {
		return false, errors.New("HTTP pull writer cannot confirm flush")
	}
	// Only a released ENFORCE activation uses reservations. This also keeps the
	// path shut while the enforcement build switch is closed.
	active, err := api.commandActivation(api.RDB.DB(ctx))
	if err != nil {
		return false, err
	}
	if !active.Verified || active.PolicyStamp != client.Binding.Activation {
		return false, errors.New("HTTP pull handoff requires the tenant's current enforcing activation")
	}
	if !api.qualifyAdapterSites {
		return false, errControlDeferred
	}
	return api.serveReservedPull(ctx, w, device, limit, client)
}

func (api *Api) serveReservedPull(ctx context.Context, w http.ResponseWriter, device string, limit int,
	client PullHandoffClient,
) (bool, error) {
	writer, ok := w.(interface{ FlushError() error })
	if !ok {
		return false, errors.New("HTTP pull writer cannot confirm flush")
	}
	reserved := make(map[uint]reservedPull)
	commands, err := api.pullCommands(ctx, device, limit, true, func(ctx context.Context, c *Command) (*Command, error) {
		var payload []byte
		if c.Payload != nil {
			payload = *c.Payload
			if !json.Valid(payload) {
				return nil, errors.New("HTTP pull command has an invalid stored payload")
			}
		}
		req := handoff.ReserveRequest{Binding: client.Binding, CommandToken: c.Token,
			PreviousNonce: c.DispatchNonce.String, Transport: handoff.HTTPPull, Site: handoff.SiteHTTPPull}
		req.Binding.RequestID = uuid.NewString()
		signed, err := client.Proofs.SignReserve(ctx, req)
		if err != nil {
			return nil, err
		}
		start := time.Now()
		reply, err := client.Reservations.ReserveDispatch(ctx, signed)
		if err != nil {
			return nil, err
		}
		if err := client.Proofs.VerifyReservation(ctx, signed, reply, payload); err != nil {
			return nil, err
		}
		a := reply.Body.Attempt
		if a.Request != req || a.Holder != signed.Certificate.Producer || a.DeviceToken != device || !pullAttemptMatches(a, c) {
			// Nothing was begun, so CD expires the reservation. Never sign a
			// receipt for an attempt that is not the one requested.
			return nil, errors.New("HTTP pull reservation does not match its candidate")
		}
		reserved[c.ID] = reservedPull{attempt: a, deadline: start.Add(reply.Body.Remaining)}
		// CD atomically won the row and incremented its delivery count from
		// the matched previous nonce. This copy only supplies the wire image.
		won := *c
		won.DeliveryAttempts = sql.NullInt32{Int32: c.DeliveryAttempts.Int32 + 1, Valid: true}
		return &won, nil
	})
	if err != nil {
		return false, err
	}
	return client.sendPull(ctx, w, writer.FlushError, commands, reserved)
}

// pullAttemptMatches requires the reservation to name this exact command image.
func pullAttemptMatches(a handoff.Attempt, c *Command) bool {
	return a.ReservationID != "" && a.ReservationID != a.Request.Binding.RequestID && a.Number > 0 &&
		a.CommandID == c.ID && a.CreatedAt.UnixMicro() == c.CreatedAt.UnixMicro() &&
		// CD resolves the incarnation of a row that has none and signs it.
		a.DeviceID != 0 && (!c.DeviceIncarnation.Valid || a.DeviceID == uint64(c.DeviceIncarnation.Int64)) &&
		a.DeviceToken == c.DeviceToken && a.Point == c.Name && a.Effect == commandEffect(*c) &&
		a.PayloadHash == payloadHash(*c) && a.PreviousStatus == c.Status &&
		a.WinningNonce != "" && a.WinningNonce != a.Request.PreviousNonce &&
		(a.Admission.Result == control.OutcomeAdmitted || a.Admission.Result == control.OutcomeManualOverHold)
}

// pullHandoffWire preserves the existing device response, including the encoder's newline.
type pullHandoffWire struct {
	Token        string          `json:"token"`
	Name         string          `json:"name"`
	Payload      json.RawMessage `json:"payload,omitempty"`
	DeliveryMode string          `json:"deliveryMode,omitempty"`
	Attempt      int             `json:"attempt"`
	ExpiresAt    *string         `json:"expiresAt,omitempty"`
}

func (client PullHandoffClient) sendPull(ctx context.Context, w http.ResponseWriter, flush func() error,
	commands []*PulledCommand, reserved map[uint]reservedPull,
) (bool, error) {
	var cleanupErr error
	for len(commands) > 0 {
		var discarded []handoff.Attempt
		commands = slices.DeleteFunc(commands, func(c *PulledCommand) bool {
			r := reserved[c.Command.ID]
			if ctx.Err() == nil && time.Until(r.deadline) > 0 {
				return false
			}
			discarded = append(discarded, r.attempt)
			return true
		})
		if err := client.settlePull(ctx, discarded, handoff.Digest{}, handoff.DefinitiveNoSend, PullHandoffEvidence{}); err != nil {
			cleanupErr = errors.Join(cleanupErr, err)
		}
		if len(commands) == 0 {
			break
		}
		items := make([]pullHandoffWire, 0, len(commands))
		attempts := make([]handoff.Attempt, 0, len(commands))
		var earliest time.Time
		for _, pulled := range commands {
			c := pulled.Command
			r := reserved[c.ID]
			attempts = append(attempts, r.attempt)
			if earliest.IsZero() || r.deadline.Before(earliest) {
				earliest = r.deadline
			}
			item := pullHandoffWire{Token: c.Token, Name: c.Name, DeliveryMode: c.DeliveryMode.String, Attempt: pulled.Attempt}
			if c.Payload != nil {
				item.Payload = json.RawMessage(*c.Payload)
			}
			if c.ExpiresAt.Valid {
				item.ExpiresAt = gql.FormatTime(c.ExpiresAt.Time)
			}
			items = append(items, item)
		}
		body, err := json.Marshal(struct {
			Commands []pullHandoffWire `json:"commands"`
		}{Commands: items})
		body = append(body, '\n')
		if err != nil || len(body) > handoff.MaxPullBytes {
			return false, errors.Join(cleanupErr, err, errors.New("HTTP pull batch could not be encoded within its byte limit"),
				client.settlePull(ctx, attempts, handoff.Digest{}, handoff.DefinitiveNoSend, PullHandoffEvidence{}))
		}
		bounded, cancel := context.WithDeadline(ctx, earliest)
		if bounded.Err() != nil {
			cancel()
			continue // recheck the candidates and rebuild without expired members
		}
		send := handoff.Send{Attempts: attempts, WireHash: sha256.Sum256(body)}
		begin, hash, err := client.Proofs.SignBegin(bounded, send)
		if bounded.Err() != nil {
			cancel()
			continue
		}
		if err != nil {
			cancel()
			return false, errors.Join(cleanupErr, err,
				client.settlePull(ctx, attempts, handoff.Digest{}, handoff.DefinitiveNoSend, PullHandoffEvidence{}))
		}
		if hash == (handoff.Digest{}) {
			cancel()
			// Without it no settlement could name the send, so never start one.
			return false, errors.Join(cleanupErr, errors.New("HTTP pull begin has no signed digest"),
				client.settlePull(ctx, attempts, handoff.Digest{}, handoff.DefinitiveNoSend, PullHandoffEvidence{}))
		}
		once, err := client.Reservations.BeginSend(bounded, begin)
		if err != nil || once == nil {
			cancel()
			// A lost begin may have committed. Look up status for diagnosis
			// only. Neither status nor a timeout confers a new send right.
			return false, errors.Join(cleanupErr, err, errors.New("HTTP pull begin returned no usable authorization"),
				client.lookupPull(ctx, attempts))
		}
		auth := once.Authorization()
		err = client.Proofs.VerifyAuthorization(bounded, auth, begin)
		if err == nil && !auth.Body.Grants(hash, attempts[0].Holder) {
			err = errors.New("HTTP pull authorization answers another begin")
		}
		if err != nil {
			cancel()
			// The right is always unused when it is returned and stays unused here.
			return false, errors.Join(cleanupErr, err,
				client.settlePull(ctx, attempts, hash, handoff.DefinitiveNoSend, PullHandoffEvidence{}))
		}
		evidence := PullHandoffEvidence{Size: len(body)}
		var called atomic.Bool
		err = once.Consume(func(remaining time.Duration) error {
			// The wrapper must refuse reuse. Never write twice if it does not.
			if !called.CompareAndSwap(false, true) {
				return errors.New("HTTP pull authorization already consumed")
			}
			if remaining <= 0 || bounded.Err() != nil {
				return errors.New("HTTP pull start budget expired")
			}
			deadline := time.Now().Add(remaining)
			if earliest.Before(deadline) {
				deadline = earliest
			}
			// Last, so that no refusal leaves a deadline on the connection.
			if err := http.NewResponseController(w).SetWriteDeadline(deadline); err != nil {
				return err
			}
			w.Header().Set("Content-Type", "application/json")
			evidence.WriteStarted = true
			n, err := w.Write(body)
			evidence.Written = n
			if err != nil {
				return err
			}
			if n != len(body) {
				return io.ErrShortWrite
			}
			if err := flush(); err != nil {
				return err
			}
			evidence.Flushed = true
			return nil
		})
		cancel()
		outcome := handoff.DefinitiveNoSend
		if evidence.WriteStarted {
			outcome = handoff.Indeterminate
			if evidence.Flushed && err == nil {
				outcome = handoff.ConfirmedHandoff
			}
		}
		if !evidence.WriteStarted && err == nil {
			err = errors.New("HTTP pull authorization did not invoke the writer")
		}
		return evidence.WriteStarted, errors.Join(cleanupErr, err, client.settlePull(ctx, attempts, hash, outcome, evidence))
	}
	return false, errors.Join(cleanupErr, ctx.Err())
}

func (client PullHandoffClient) settlePull(ctx context.Context, attempts []handoff.Attempt, sendHash handoff.Digest,
	outcome handoff.Outcome, evidence PullHandoffEvidence,
) error {
	if len(attempts) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	var joined error
	receipts := make([]handoff.Envelope[handoff.Settlement], 0, len(attempts))
	for _, a := range attempts {
		settlement := handoff.Settlement{Attempt: a, SendHash: sendHash, Outcome: outcome}
		receipt, err := client.Proofs.SignSettlement(ctx, settlement, evidence)
		if err == nil {
			err = client.Outbox.Put(ctx, receipt)
		}
		if err != nil {
			joined = errors.Join(joined, fmt.Errorf("recording HTTP pull settlement: %w", err))
			continue
		}
		receipts = append(receipts, receipt)
	}
	for _, receipt := range receipts {
		if err := client.submitSettlement(ctx, receipt); err != nil {
			joined = errors.Join(joined, fmt.Errorf("submitting HTTP pull settlement: %w", err))
		}
	}
	return joined
}

// submitSettlement retires a receipt only on CD's verified answer for the same
// attempt and outcome. Anything else leaves it in the outbox to be retried: an
// unsettled attempt would otherwise hold the tenant's gate with no receipt left.
func (client PullHandoffClient) submitSettlement(ctx context.Context, receipt handoff.Envelope[handoff.Settlement]) error {
	attempt := receipt.Body.Attempt
	reply, err := client.Reservations.SettleDispatch(ctx, receipt)
	if err != nil {
		return err
	}
	if err := client.Proofs.VerifyStatus(ctx, reply, attempt.Request.Binding); err != nil {
		return err
	}
	if reply.Body.Nonce != "" || reply.Body.Attempt != attempt || !settlementStands(receipt.Body.Outcome, reply.Body.State) {
		return errors.New("CD did not confirm the settlement")
	}
	return client.Outbox.Complete(ctx, receipt)
}

func (client PullHandoffClient) lookupPull(ctx context.Context, attempts []handoff.Attempt) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	var joined error
	for _, a := range attempts {
		request, err := client.Proofs.SignLookup(ctx, a.Request.Binding)
		if err == nil {
			var reply handoff.Envelope[handoff.Status]
			if reply, err = client.Reservations.GetDispatchAttempt(ctx, request); err == nil {
				err = client.Proofs.VerifyStatus(ctx, reply, a.Request.Binding)
			}
			if err == nil && (reply.Body.Nonce != "" || reply.Body.Attempt != a) {
				err = errors.New("CD returned another attempt's status")
			}
		}
		joined = errors.Join(joined, err)
	}
	return joined
}

// settlementStands reports that CD's state keeps this outcome. An UNKNOWN receipt
// can be answered after reconciliation has already proved what happened.
func settlementStands(outcome handoff.Outcome, state handoff.AttemptState) bool {
	return state == handoff.AttemptState(outcome) ||
		outcome == handoff.Indeterminate && (state == handoff.NotSent || state == handoff.HandedOff)
}
