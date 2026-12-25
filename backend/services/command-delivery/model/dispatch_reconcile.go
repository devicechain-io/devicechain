// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

var _ h.Reconciler = (*DispatchStore)(nil)

// Read under the gate lock. A failed receipt lookup must never certify a send.
func attemptStatus(tx *gorm.DB, r dispatchReservation) (h.Status, error) {
	status := h.Status{Attempt: r.Attempt, State: r.State, Disposition: h.Disposition{Kind: h.NoHandoff}}
	if r.State == h.HandedOff {
		var end handoffReceipt
		b := r.receiptBinding()
		err := requestAt(tx, b).Where("sequence = ? AND phase IN ?", b.GateSequence, endedPhases).Take(&end).Error
		switch {
		case errors.Is(err, gorm.ErrRecordNotFound):
			status.Disposition.Kind = h.Confirmed
		case err != nil:
			return h.Status{}, err
		default:
			d := &status.Disposition
			if json.Unmarshal([]byte(end.Envelope), d) != nil || string(d.Kind) != end.Phase || !status.Valid() {
				return h.Status{}, errControlDeferred
			}
		}
	}
	return status, nil
}

// unresolvedCursor is a place in one tenant incarnation's unresolved attempts.
type unresolvedCursor struct {
	Tenant      string
	Incarnation uint
	Sequence    int64
	RequestID   string
}

func (c unresolvedCursor) encode() (string, error) {
	data, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(data), nil
}

// decodeUnresolved accepts only a cursor this scan could have issued.
func decodeUnresolved(s string, b h.Binding) (unresolvedCursor, error) {
	var c unresolvedCursor
	data, err := base64.RawURLEncoding.DecodeString(s)
	if err == nil {
		err = json.Unmarshal(data, &c)
	}
	if err != nil {
		return c, errors.Join(errControlDeferred, err)
	}
	again, err := c.encode()
	if err != nil || again != s || c.Tenant != b.Activation.Tenant || c.Incarnation != b.Incarnation || c.Sequence <= 0 {
		return c, errors.Join(errControlDeferred, err)
	}
	// Only the form the column returns. Another spelling fails in PostgreSQL.
	if id, err := uuid.Parse(c.RequestID); err != nil || id == uuid.Nil || id.String() != c.RequestID {
		return c, errors.Join(errControlDeferred, err)
	}
	return c, nil
}

// ListUnresolvedAttempts pages the attempts only the reconciler can resolve.
// The oldest gate sequence comes first, since those block a hold or a purge.
// A RESERVED attempt is not listed: CD revokes it itself. On an OPEN gate it can
// begin behind the cursor, so only a pass over a SEALED gate is complete.
func (s *DispatchStore) ListUnresolvedAttempts(ctx context.Context, in h.Envelope[h.ListUnresolvedRequest]) (h.Envelope[h.ListUnresolvedReply], error) {
	var out h.Envelope[h.ListUnresolvedReply]
	q := in.Body
	if !q.Valid() || in.Certificate.Producer.Workload != h.WorkloadReconciler {
		return out, errControlDeferred
	}
	err := s.locked(ctx, q.Binding, func(tx *gorm.DB, _ dispatchGate) error {
		if _, err := s.verify(tx, h.OpInspect, "", in,
			DispatchExpected{Workload: h.WorkloadReconciler, Binding: q.Binding}); err != nil {
			return err
		}
		scan := tx.Where("tenant_id = ? AND incarnation = ? AND state IN ?", q.Binding.Activation.Tenant, q.Binding.Incarnation, []h.AttemptState{h.InFlight, h.Unknown})
		if q.Cursor != "" {
			after, err := decodeUnresolved(q.Cursor, q.Binding)
			if err != nil {
				return err
			}
			scan = scan.Where("(sequence, request_id) > (?, ?)", after.Sequence, after.RequestID)
		}
		var rows []dispatchReservation
		if err := scan.Order("sequence, request_id").Limit(q.Limit + 1).Find(&rows).Error; err != nil {
			return errors.Join(errControlDeferred, err)
		}
		out.Body.Request = q
		if len(rows) > q.Limit {
			rows = rows[:q.Limit]
			last := rows[q.Limit-1]
			var err error
			if out.Body.NextCursor, err = (unresolvedCursor{last.TenantId, last.Incarnation, last.Sequence, last.RequestID}).encode(); err != nil {
				return err
			}
		}
		for _, r := range rows {
			out.Body.References = append(out.Body.References, r.Attempt.Request.Binding)
		}
		if !out.Body.Answers(q) {
			return errControlDeferred
		}
		_, err := s.Authority.Sign(ctx, q.Binding, h.OpStatus, in.Certificate.Producer, &out)
		return err
	})
	if err != nil {
		return h.Envelope[h.ListUnresolvedReply]{}, err
	}
	return out, nil
}

// InspectAttempt lets the reconciler read an attempt it does not hold. The
// echoed nonce separates this answer from an older one.
func (s *DispatchStore) InspectAttempt(ctx context.Context, in h.Envelope[h.AttemptQuery]) (h.Envelope[h.Status], error) {
	var out h.Envelope[h.Status]
	q := in.Body
	if !q.Valid() || in.Certificate.Producer.Workload != h.WorkloadReconciler {
		return out, errControlDeferred
	}
	err := s.locked(ctx, q.Binding, func(tx *gorm.DB, _ dispatchGate) error {
		r, err := storedAttempt(tx, q.Binding)
		if err != nil {
			return err
		}
		if _, err := s.verify(tx, h.OpInspect, "", in,
			DispatchExpected{Workload: h.WorkloadReconciler, Binding: r.Attempt.Request.Binding}); err != nil {
			return err
		}
		out.Body, err = attemptStatus(tx, r)
		if err != nil {
			return err
		}
		out.Body.Nonce = q.Nonce
		_, err = s.Authority.Sign(ctx, q.Binding, h.OpStatus, in.Certificate.Producer, &out)
		return err
	})
	if err != nil {
		return h.Envelope[h.Status]{}, err
	}
	return out, nil
}

// ReviewBegin lets the reconciler read the begin that covers an attempt: its
// digest and, for an HTTP response, every command sent with it in order.
func (s *DispatchStore) ReviewBegin(ctx context.Context, in h.Envelope[h.AttemptQuery]) (h.Envelope[h.BeginReview], error) {
	var out h.Envelope[h.BeginReview]
	q := in.Body
	if !q.Valid() || in.Certificate.Producer.Workload != h.WorkloadReconciler {
		return out, errControlDeferred
	}
	err := s.locked(ctx, q.Binding, func(tx *gorm.DB, _ dispatchGate) error {
		r, err := storedAttempt(tx, q.Binding)
		if err != nil {
			return err
		}
		if _, err := s.verify(tx, h.OpInspect, "", in,
			DispatchExpected{Workload: h.WorkloadReconciler, Binding: r.Attempt.Request.Binding}); err != nil {
			return err
		}
		send, digest, err := storedBegin(tx, r)
		if err != nil {
			return err
		}
		out.Body = h.BeginReview{Query: q, SendHash: digest, WireHash: send.WireHash, Attempts: send.Attempts}
		if !out.Body.Answers(q) {
			return errControlDeferred
		}
		_, err = s.Authority.Sign(ctx, q.Binding, h.OpStatus, in.Certificate.Producer, &out)
		return err
	})
	if err != nil {
		return h.Envelope[h.BeginReview]{}, err
	}
	return out, nil
}

// storedBegin pins recovery to the recorded right to send, including the
// signed order and membership of a batch. It proves no transmission.
func storedBegin(tx *gorm.DB, r dispatchReservation) (h.Send, h.Digest, error) {
	begin, err := receiptAt(tx, r.Attempt.Request.Binding, string(h.OpBegin))
	var send h.Envelope[h.Send]
	if err != nil {
		return send.Body, h.Digest{}, errors.Join(errControlDeferred, err)
	}
	if err := json.Unmarshal([]byte(begin.Envelope), &send); err != nil {
		return send.Body, h.Digest{}, errors.Join(errControlDeferred, err)
	}
	covered := slices.ContainsFunc(send.Body.Attempts, func(a h.Attempt) bool { return sameAttempt(a, r.Attempt) })
	if !bytes.Equal(begin.Digest, r.SendHash) || !covered {
		return h.Send{}, h.Digest{}, errControlDeferred
	}
	return send.Body, h.Digest(begin.Digest), nil
}

// ReconcileAttempt resolves an attempt whose holder can no longer report it.
// Only records judged by the authority resolve it, never elapsed time.
// Operator decisions still require their own verification and receipt.
func (s *DispatchStore) ReconcileAttempt(ctx context.Context, in h.Envelope[h.Reconciliation]) (h.Envelope[h.Status], error) {
	var out h.Envelope[h.Status]
	report := in.Body
	by := in.Certificate.Producer
	if !report.Valid(by) {
		return out, errControlDeferred
	}
	if report.Outcome == h.AssumedHandoff {
		return out, fmt.Errorf("%w: this build does not accept an operator decision", errControlDeferred)
	}
	next := report.FinalState()
	b := report.Attempt.Request.Binding
	err := s.locked(ctx, b, func(tx *gorm.DB, _ dispatchGate) error {
		r, err := storedAttempt(tx, report.Attempt.Request.Binding)
		if err != nil || !sameAttempt(r.Attempt, report.Attempt) {
			return errors.Join(errControlDeferred, err)
		}
		phase := string(h.OpReconcile)
		digest, err := s.verify(tx, h.OpReconcile, phase, in,
			DispatchExpected{Workload: h.WorkloadReconciler, Binding: b, Attempts: []h.Attempt{r.Attempt}})
		if err != nil {
			return err
		}
		_, err = receiptAt(tx, b, phase)
		switch {
		case err == nil: // An exact replay, which verify matched.
			if r.State != next || r.Rejected != report.Rejected {
				return errControlDeferred
			}
		case !errors.Is(err, gorm.ErrRecordNotFound):
			return err
		case r.State != h.InFlight && r.State != h.Unknown:
			return errControlDeferred
		default:
			send, begin, err := storedBegin(tx, r)
			if err != nil {
				return err
			}
			// One response is one wire write: its members cannot be reconciled to
			// opposite outcomes.
			if err := s.siblingsAgree(tx, r, send, next); err != nil {
				return err
			}
			if err := s.Authority.ProveReconciliation(ctx, in, send, begin, r.State); err != nil {
				return errors.Join(errControlDeferred, err)
			}
			if err := saveReceipt(tx, b, phase, by, in, digest); err != nil {
				return err
			}
			if err := s.discharge(tx, r, next, report.Rejected); err != nil {
				return err
			}
			r.State = next
		}
		// The nonce belongs to a read, so this reply has none.
		out.Body, err = attemptStatus(tx, r)
		if err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return h.Envelope[h.Status]{}, err
	}
	// Commit the decision before preparing its reply. A signer failure leaves
	// the resolution and its receipt available for an exact replay.
	if _, err := s.Authority.Sign(ctx, b, h.OpStatus, by, &out); err != nil {
		return h.Envelope[h.Status]{}, err
	}
	return out, nil
}

// siblingsAgree refuses an outcome that contradicts a sibling of the same send:
// a member already handed off cannot be reconciled as never sent, nor the reverse.
func (s *DispatchStore) siblingsAgree(tx *gorm.DB, r dispatchReservation, send h.Send, next h.AttemptState) error {
	for _, a := range send.Attempts {
		if sameAttempt(a, r.Attempt) {
			continue
		}
		sibling, err := storedAttempt(tx, a.Request.Binding)
		if err != nil {
			return errors.Join(errControlDeferred, err)
		}
		if !bytes.Equal(sibling.SendHash, r.SendHash) {
			return errControlDeferred
		}
		if sibling.State == h.HandedOff && next == h.NotSent || sibling.State == h.NotSent && next == h.HandedOff {
			return errControlDeferred
		}
	}
	return nil
}
