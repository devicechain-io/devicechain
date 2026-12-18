// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"context"
	"errors"
	"sync/atomic"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type sendRight struct {
	used  atomic.Bool
	until time.Time
}

func (r *sendRight) Consume(send func(time.Duration) error) error {
	if !r.used.CompareAndSwap(false, true) || send == nil {
		return errControlDeferred
	}
	left := time.Until(r.until)
	if left <= 0 {
		return errControlDeferred
	}
	return send(left)
}

func transitionAttempt(tx *gorm.DB, r dispatchReservation, next h.AttemptState, hash []byte) error {
	values := map[string]any{"state": next}
	if hash != nil {
		values["send_hash"] = hash
	}
	res := requestAt(tx.Model(&dispatchReservation{}), r.Attempt.Request.Binding).
		Where("state = ? AND winning_nonce = ? AND reservation_id = ?", r.State, r.WinningNonce, r.ReservationID).Updates(values)
	if res.Error != nil || res.RowsAffected != 1 {
		return errors.Join(errControlDeferred, res.Error)
	}
	return nil
}

func (s *DispatchStore) BeginSend(ctx context.Context, in h.Envelope[h.Send]) (h.SendOnce, error) {
	started := time.Now()
	list := in.Body.Attempts
	if len(list) == 0 || len(list) > h.MaxPullBatch || in.Body.WireHash == (h.Digest{}) {
		return nil, errControlDeferred
	}
	first := list[0]
	b := first.Request.Binding
	hash, err := s.verify(ctx, b, h.OpBegin, "", in)
	if err != nil || first.Holder != in.Certificate.Producer || len(list) > 1 && first.Request.Site != h.SiteHTTPPull {
		return nil, errors.Join(errControlDeferred, err)
	}
	var reply h.Envelope[h.Authorization]
	err = s.locked(ctx, b, func(tx *gorm.DB, g dispatchGate) error {
		if g.State != h.BeginRequires || g.Sequence != b.GateSequence {
			return errControlDeferred
		}
		// Lock every command first, in the order a batch cancellation does.
		// The response order is the holder's, and admission locks coverage,
		// floor and verdicts after each command.
		ids := make([]uint, len(list))
		for n, a := range list {
			ids[n] = a.CommandID
		}
		var held []uint
		if err := tx.Model(&Command{}).Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("tenant_id = ? AND id IN ?", g.TenantId, ids).Order("id").Pluck("id", &held).Error; err != nil {
			return err
		}
		deadline := in.ValidUntil
		for _, a := range list {
			binding := a.Request.Binding
			if binding != g.binding(binding.RequestID) || a.Holder != first.Holder || a.DeviceID != first.DeviceID || a.DeviceToken != first.DeviceToken || a.Request.Site != first.Request.Site {
				return errControlDeferred
			}
			var r dispatchReservation
			if err := requestAt(tx, binding).Take(&r).Error; err != nil || r.State != h.Reserved || !sameAttempt(r.Attempt, a) {
				return errors.Join(errControlDeferred, err)
			}
			if err := s.checkBegin(tx, r); err != nil {
				return err
			}
			if a.StartBefore.Before(deadline) {
				deadline = a.StartBefore
			}
			if err := transitionAttempt(tx, r, h.InFlight, hash[:]); err != nil {
				return err
			}
			if err := saveReceipt(tx, binding, string(h.OpBegin), a.Holder, in, hash); err != nil {
				return err
			}
		}
		now, err := rdb.WallNow(tx, time.Now)
		if err != nil || !deadline.After(now) {
			return errors.Join(errControlDeferred, err)
		}
		reply.Body = h.Authorization{SendHash: hash, Holder: first.Holder, Remaining: deadline.Sub(now)}
		digest, err := s.Authority.Sign(ctx, h.OpAuthorize, first.Holder, &reply)
		if err != nil {
			return err
		}
		return saveReceipt(tx, b, string(h.OpAuthorize), reply.Certificate.Producer, reply, digest)
	})
	if err != nil {
		return nil, err
	}
	// Even a failed verification here leaves the committed obligation in place.
	if _, err := s.verify(ctx, b, h.OpAuthorize, "", reply); err != nil {
		return nil, err
	}
	until := started.Add(reply.Body.Remaining)
	if reply.Body.SendHash != hash || reply.Body.Holder != first.Holder || !time.Now().Before(until) {
		return nil, errControlDeferred
	}
	return &sendRight{until: until}, nil
}

func (s *DispatchStore) checkBegin(tx *gorm.DB, r dispatchReservation) error {
	a := r.Attempt
	var c Command
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND status = ? AND dispatch_nonce = ? AND delivered_time IS NULL", a.CommandID, CommandSent.String(), a.WinningNonce).Take(&c).Error; err != nil || !sameCommand(c, r.Original) || a.PayloadHash != payloadHash(c) {
		return errors.Join(errControlDeferred, err)
	}
	now, err := rdb.WallNow(tx, time.Now)
	if err != nil || !a.StartBefore.After(now) {
		return errors.Join(errControlDeferred, err)
	}
	var eligible int64
	if err := s.API.dispatchCandidate(tx, c, now).Where("(batch_id IS NULL OR EXISTS (?))", s.API.liveBatch(tx.Statement.Context)).Count(&eligible).Error; err != nil || eligible != 1 {
		return errors.Join(errControlDeferred, err)
	}
	active := control.Activation{PolicyStamp: a.Request.Binding.Activation, Mode: control.ModeEnforce, Verified: true}
	row, err := s.API.dispatchAdmission(tx, &r.Original, active, &c)
	if err != nil {
		return err
	}
	d := row.Decision
	if *d.Generation != a.Admission.Generation || *d.FloorCoverageEpoch != a.Admission.FloorCoverageEpoch ||
		*d.DeviceCoverage != a.Admission.DeviceCoverage || d.CoverageEpoch != a.Admission.CoverageEpoch ||
		d.Result != a.Admission.Result || d.ClaimToken != a.Admission.ClaimToken || d.ObservedAt.UnixMicro() < a.Admission.ObservedAt.UnixMicro() ||
		d.ValidUntil.Before(a.StartBefore) {
		return errControlDeferred
	}
	return nil
}

func (s *DispatchStore) GetDispatchAttempt(ctx context.Context, in h.Envelope[h.Binding]) (h.Envelope[h.Status], error) {
	var out h.Envelope[h.Status]
	b := in.Body
	if _, err := s.verify(ctx, b, h.OpGetAttempt, "", in); err != nil {
		return out, err
	}
	err := s.locked(ctx, b, func(tx *gorm.DB, g dispatchGate) error {
		var r dispatchReservation
		if err := requestAt(tx, b).Take(&r).Error; err != nil || r.Attempt.Request.Binding != b || in.Certificate.Producer != r.Attempt.Holder {
			return errors.Join(errControlDeferred, err)
		}
		out.Body = h.Status{Attempt: r.Attempt, State: r.State}
		_, err := s.Authority.Sign(ctx, h.OpStatus, r.Attempt.Holder, &out)
		return err
	})
	if err != nil {
		return h.Envelope[h.Status]{}, err
	}
	return out, nil
}

func (s *DispatchStore) SettleDispatch(ctx context.Context, in h.Envelope[h.Settlement]) (h.Envelope[h.Status], error) {
	var out h.Envelope[h.Status]
	report := in.Body
	a := report.Attempt
	b := a.Request.Binding
	next := h.AttemptState(report.Outcome)
	if next != h.NotSent && next != h.HandedOff && next != h.Unknown {
		return out, errControlDeferred
	}
	phase := string(h.OpSettle) + "/" + string(next)
	digest, err := s.verify(ctx, b, h.OpSettle, phase, in)
	if err != nil || report.EvidenceHash == (h.Digest{}) {
		return out, errors.Join(errControlDeferred, err)
	}
	err = s.locked(ctx, b, func(tx *gorm.DB, g dispatchGate) error {
		var r dispatchReservation
		if err := requestAt(tx, b).Take(&r).Error; err != nil || !sameAttempt(r.Attempt, a) {
			return errors.Join(errControlDeferred, err)
		}
		receipt, err := receiptAt(tx, b, phase)
		switch {
		case err == nil:
			if h.Digest(receipt.Digest) != digest {
				return errControlDeferred
			}
		case !errors.Is(err, gorm.ErrRecordNotFound):
			return err
		default:
			switch r.State {
			case h.Reserved, h.NotSent:
				// CD may have revoked this attempt first. The holder's own
				// report that it never began agrees, so record it.
				if len(r.SendHash) != 0 || next != h.NotSent || report.SendHash != (h.Digest{}) || in.Certificate.Producer != a.Holder {
					return errControlDeferred
				}
			case h.InFlight, h.Unknown:
				if !bytes.Equal(r.SendHash, report.SendHash[:]) || next == h.Unknown && (r.State == h.Unknown || in.Certificate.Producer != a.Holder) {
					return errControlDeferred
				}
			default:
				return errControlDeferred
			}
			if err := s.Authority.ProveSettlement(ctx, in, r.State); err != nil {
				return err
			}
			if err := saveReceipt(tx, b, phase, in.Certificate.Producer, in, digest); err != nil {
				return err
			}
			if r.State == next {
				break
			}
			if err := transitionAttempt(tx, r, next, nil); err != nil {
				return err
			}
			if next == h.NotSent {
				if err := s.repairCancelled(tx, r); err != nil {
					return err
				}
			}
			r.State = next
		}
		out.Body = h.Status{Attempt: a, State: r.State}
		return nil
	})
	if err != nil {
		return h.Envelope[h.Status]{}, err
	}
	if _, err := s.Authority.Sign(ctx, h.OpStatus, in.Certificate.Producer, &out); err != nil {
		return h.Envelope[h.Status]{}, err
	}
	return out, nil
}

// Only repair the exact winner. Keep the spent nonce so an old broker
// envelope cannot become usable again. Never undo an ACK or terminal row.
// A command of a cancelled batch stops here instead of returning to the queue.
// Lock the batch before the command, as the cancellation does.
func (s *DispatchStore) repairCancelled(tx *gorm.DB, r dispatchReservation) error {
	live := true
	if r.Original.BatchId.Valid {
		var batch CommandBatch
		err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Where("tenant_id = ? AND id = ?", r.TenantId, r.Original.BatchId.Int64).Take(&batch).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		live = err == nil && !batch.CancelledAt.Valid
	}
	var c Command
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND status = ? AND dispatch_nonce = ? AND delivered_time IS NULL", r.CommandID, CommandSent.String(), r.WinningNonce).Take(&c).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil || !sameCommand(c, r.Original) || payloadHash(c) != r.Attempt.PayloadHash {
		return err
	}
	updates := map[string]any{"status": r.Original.Status, "sent_time": nil}
	switch {
	case !live:
		updates = terminalUpdate(CommandCancelled, OutcomeNotDelivered, updates)
	case r.Original.Status != CommandSent.String():
	case r.Attempt.Request.Site == h.SiteHTTPPull:
		// An earlier pull did hand this command out, at that time.
		updates["sent_time"] = r.Original.SentTime
	default:
		// The broker handed it to an adapter that never sent it on.
		updates["status"] = CommandQueued.String()
	}
	if r.Attempt.Request.Site == h.SiteHTTPPull {
		if !c.DeliveryAttempts.Valid || c.DeliveryAttempts.Int32 != r.Original.DeliveryAttempts.Int32+1 {
			return nil
		}
		updates["delivery_attempts"] = r.Original.DeliveryAttempts
	}
	return tx.Model(&c).Where("id = ? AND dispatch_nonce = ?", r.CommandID, r.WinningNonce).Updates(updates).Error
}
