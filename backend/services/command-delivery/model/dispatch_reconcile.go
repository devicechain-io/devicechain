// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"

	h "github.com/devicechain-io/dc-microservice/handoff"
	"gorm.io/gorm"
)

var _ h.Reconciler = (*DispatchStore)(nil)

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
		out.Body = h.Status{Attempt: r.Attempt, State: r.State, Nonce: q.Nonce}
		_, err = s.Authority.Sign(ctx, h.OpStatus, in.Certificate.Producer, &out)
		return err
	})
	if err != nil {
		return h.Envelope[h.Status]{}, err
	}
	return out, nil
}

// ReconcileAttempt resolves an attempt whose holder can no longer report it.
// Only records judged by the authority resolve it, never elapsed time.
func (s *DispatchStore) ReconcileAttempt(ctx context.Context, in h.Envelope[h.Reconciliation]) (h.Envelope[h.Status], error) {
	var out h.Envelope[h.Status]
	report := in.Body
	by := in.Certificate.Producer
	if !report.Valid(by) {
		return out, errControlDeferred
	}
	next := h.AttemptState(report.Outcome)
	err := s.locked(ctx, report.Attempt.Request.Binding, func(tx *gorm.DB, _ dispatchGate) error {
		r, err := storedAttempt(tx, report.Attempt.Request.Binding)
		if err != nil || !sameAttempt(r.Attempt, report.Attempt) {
			return errors.Join(errControlDeferred, err)
		}
		b, phase := r.Attempt.Request.Binding, string(h.OpReconcile)
		digest, err := s.verify(tx, h.OpReconcile, phase, in,
			DispatchExpected{Workload: h.WorkloadReconciler, Binding: b, Attempts: []h.Attempt{r.Attempt}})
		if err != nil {
			return err
		}
		_, err = receiptAt(tx, b, phase)
		switch {
		case err == nil: // An exact replay, which verify matched.
		case !errors.Is(err, gorm.ErrRecordNotFound):
			return err
		case r.State != h.InFlight && r.State != h.Unknown:
			return errControlDeferred
		default:
			if err := s.Authority.ProveReconciliation(ctx, in, r.State); err != nil {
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
		out.Body = h.Status{Attempt: r.Attempt, State: r.State}
		_, err = s.Authority.Sign(ctx, h.OpStatus, by, &out)
		return err
	})
	if err != nil {
		return h.Envelope[h.Status]{}, err
	}
	return out, nil
}
