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
	"time"

	"github.com/google/uuid"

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
	SignSettlement(context.Context, handoff.Settlement, PullHandoffEvidence) (handoff.Envelope[handoff.Settlement], error)
	SignLookup(context.Context, handoff.Binding) (handoff.Envelope[handoff.Binding], error)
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
type PullSettlementOutbox interface {
	Put(context.Context, handoff.Envelope[handoff.Settlement]) error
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
		if a.Request != req || a.Holder != signed.Certificate.Producer || a.CommandID != c.ID || !a.CreatedAt.Equal(c.CreatedAt) ||
			a.DeviceToken != device || a.PreviousStatus != c.Status || a.WinningNonce == "" ||
			a.WinningNonce == req.PreviousNonce {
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
		once, err := client.Reservations.BeginSend(bounded, begin)
		if err != nil || once == nil {
			cancel()
			// A lost begin may have committed. Look up status for diagnosis
			// only. Neither status nor a timeout confers a new send right.
			return false, errors.Join(cleanupErr, err, errors.New("HTTP pull begin returned no usable authorization"),
				client.lookupPull(ctx, attempts))
		}
		evidence := PullHandoffEvidence{Size: len(body)}
		err = once.Consume(func(remaining time.Duration) error {
			if remaining <= 0 || bounded.Err() != nil {
				return errors.New("HTTP pull start budget expired")
			}
			deadline := time.Now().Add(remaining)
			if earliest.Before(deadline) {
				deadline = earliest
			}
			if err := http.NewResponseController(w).SetWriteDeadline(deadline); err != nil {
				return err
			}
			w.Header().Set("Content-Type", "application/json")
			if bounded.Err() != nil || time.Until(deadline) <= 0 {
				return errors.New("HTTP pull start budget expired")
			}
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
		if _, err := client.Reservations.SettleDispatch(ctx, receipt); err != nil {
			joined = errors.Join(joined, fmt.Errorf("submitting HTTP pull settlement: %w", err))
		}
	}
	return joined
}

func (client PullHandoffClient) lookupPull(ctx context.Context, attempts []handoff.Attempt) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	var joined error
	for _, a := range attempts {
		request, err := client.Proofs.SignLookup(ctx, a.Request.Binding)
		if err == nil {
			_, err = client.Reservations.GetDispatchAttempt(ctx, request)
		}
		joined = errors.Join(joined, err)
	}
	return joined
}
