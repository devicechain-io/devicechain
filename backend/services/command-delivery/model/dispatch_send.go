// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// sendChecked runs after a right's last check commits and before its wire
// call. Tests pause a sender there; it is nil in production.
var sendChecked atomic.Pointer[func()]

type sendRight struct {
	deliver func(func(time.Time) error) error
	used    atomic.Bool
	reply   h.Envelope[h.Authorization]
}

// Authorization returns the signed answer for the holder to verify.
func (r *sendRight) Authorization() h.Envelope[h.Authorization] { return r.reply }

func (r *sendRight) Consume(send func(startBy time.Time) error) error {
	if !r.used.CompareAndSwap(false, true) || send == nil {
		return errControlDeferred
	}
	return r.deliver(send)
}

func transitionAttempt(tx *gorm.DB, r dispatchReservation, next h.AttemptState, values map[string]any) error {
	values["state"] = next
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
	if first.Holder != in.Certificate.Producer || len(list) > 1 && first.Request.Site != h.SiteHTTPPull {
		return nil, errControlDeferred
	}
	var original Command
	stored := make([]h.Attempt, len(list))
	var reply h.Envelope[h.Authorization]
	var releaseUntil time.Time
	err := s.locked(ctx, b, func(tx *gorm.DB, g dispatchGate) error {
		if err := s.deliveryOpen(tx, g); err != nil {
			return errors.Join(errControlDeferred, err)
		}
		if g.State != h.BeginRequires || g.Sequence != b.GateSequence {
			return errControlDeferred
		}
		rows := make([]dispatchReservation, len(list))
		for n, a := range list {
			// A reservation from another build cannot authorize an excluded route.
			if !s.API.validSite(a.Request) || a.Request.Binding != g.binding(a.Request.Binding.RequestID) {
				return errControlDeferred
			}
			var err error
			if rows[n], err = storedAttempt(tx, a.Request.Binding); err != nil {
				return err
			}
			stored[n] = rows[n].Attempt
		}
		original = rows[0].Original
		hash, err := s.verify(tx, h.OpBegin, "", in, expectHolder(stored...))
		if err != nil {
			return err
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
		for n, a := range list {
			r := rows[n]
			if r.State != h.Reserved || !sameAttempt(r.Attempt, a) || a.Holder != first.Holder || a.DeviceID != first.DeviceID || a.DeviceToken != first.DeviceToken || a.Request.Site != first.Request.Site {
				return errControlDeferred
			}
			if err := s.checkBegin(tx, r); err != nil {
				return err
			}
			if a.StartBefore.Before(deadline) {
				deadline = a.StartBefore
			}
			if err := transitionAttempt(tx, r, h.InFlight, map[string]any{"send_hash": hash[:]}); err != nil {
				return err
			}
			if err := saveReceipt(tx, a.Request.Binding, string(h.OpBegin), a.Holder, in, hash); err != nil {
				return err
			}
		}
		now, err := rdb.WallNow(tx, time.Now)
		if err != nil || !deadline.After(now) {
			return errors.Join(errControlDeferred, err)
		}
		reply.Body = h.Authorization{SendHash: hash, Holder: first.Holder, Remaining: deadline.Sub(now)}
		digest, err := s.Authority.Sign(ctx, b, h.OpAuthorize, first.Holder, &reply)
		if err != nil {
			return err
		}
		if err := saveReceipt(tx, b, string(h.OpAuthorize), reply.Certificate.Producer, reply, digest); err != nil {
			return err
		}
		if control.Enforced {
			releaseUntil, err = s.deliveryWindow(tx, g)
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	// Even a lost budget here leaves the committed obligation in place.
	until := started.Add(reply.Body.Remaining)
	if control.Enforced && releaseUntil.Before(until) {
		until = releaseUntil
	}
	if !time.Now().Before(until) {
		return nil, errControlDeferred
	}
	// A right can sit unspent across a hold or a stage, so its one use checks
	// again under the owner fence. The write happens after that check commits:
	// an owner step waits only 500ms for the fence and must not wait on a
	// device. The attempt stays IN_FLIGHT until its holder settles it after
	// the write, and PREPARE and COMMIT wait for that. A hold applied after the
	// check stops only later sends; this one ends by its start budget.
	// The wire is given the absolute instant fixed when the right was
	// granted, never a duration re-based later: a sender paused after this
	// check, or anywhere below it, finds that instant passed and does not
	// start. The instant bounds the START of the write, not its end.
	slices.SortFunc(stored, func(a, b h.Attempt) int { return cmp.Compare(a.CommandID, b.CommandID) })
	return &sendRight{reply: reply, deliver: func(send func(startBy time.Time) error) error {
		// One absolute budget covers pool checkout, the shared advisory
		// fence, gate and policy, including cumulative waits. Keep the
		// original context for settlement after an expired start.
		if !time.Now().Before(until) {
			return errControlDeferred
		}
		check, cancel := context.WithDeadline(ctx, until)
		defer cancel()
		// The deletion fact can be behind DM. Read the pinned device on its
		// primary before taking local locks, then recheck the local command.
		if err := s.checkDeviceAtSend(check, first, original); err != nil {
			return err
		}
		db := s.API.RDB.DB(check)
		err := db.Transaction(func(tx *gorm.DB) error {
			g, err := s.lockGate(tx, b)
			if err != nil || g.Sequence != b.GateSequence || g.State != h.GateOpen || time.Until(until) <= 0 {
				return errors.Join(errControlDeferred, err)
			}
			// Every member, on every site: a hold or a settlement can have moved any
			// one of them since the right was granted.
			for _, a := range stored {
				r, err := storedAttempt(tx, a.Request.Binding)
				if err != nil || r.State != h.InFlight || !sameAttempt(r.Attempt, a) || !bytes.Equal(r.SendHash, reply.Body.SendHash[:]) {
					return errors.Join(errControlDeferred, err)
				}
				if _, err := s.checkSendCandidate(tx, r); err != nil {
					return err
				}
				if a.Request.Site == h.SiteMQTT {
					// A crash can leave this row without a receipt, even
					// if the broker accepted the send.
					if err := transitionAttempt(tx, r, h.Unknown, map[string]any{}); err != nil {
						return err
					}
				}
			}
			window, err := s.deliveryWindow(tx, g)
			if control.Enforced && window.Before(until) {
				until = window
			}
			return err
		}, s.API.activationTx(db)...)
		if err != nil {
			return errors.Join(errControlDeferred, err)
		}
		if pause := sendChecked.Load(); pause != nil {
			(*pause)()
		}
		if !time.Now().Before(until) {
			return errControlDeferred
		}
		// A sender may have paused after COMMIT. Recheck the live mirror
		// and both floors, and pass the earlier deadline down to the wire.
		if control.Enforced {
			now := time.Now()
			end, err := s.deliveryDeadline(ctx, b, now)
			if err != nil {
				return errControlDeferred
			}
			if local := now.Add(end.Sub(now)); local.Before(until) {
				until = local
			}
			if !time.Now().Before(until) {
				return errControlDeferred
			}
		}
		return send(until)
	}}, nil
}

func sameAdmission(d control.Decision, a h.Admission) bool {
	return d.Generation != nil && *d.Generation == a.Generation && d.FloorCoverageEpoch != nil && *d.FloorCoverageEpoch == a.FloorCoverageEpoch &&
		d.DeviceCoverage != nil && *d.DeviceCoverage == a.DeviceCoverage && d.CoverageEpoch == a.CoverageEpoch &&
		d.Result == a.Result && d.ClaimToken == a.ClaimToken && d.ObservedAt != nil && d.ObservedAt.UnixMicro() >= a.ObservedAt.UnixMicro()
}

func (s *DispatchStore) checkDeviceAtSend(ctx context.Context, a h.Attempt, original Command) error {
	if s.Primary == nil {
		return errControlDeferred
	}
	current, err := s.Primary.ReadDispatch(ctx, a.Request, original)
	d := current.Decision
	if err != nil || !current.Clear || current.Binding != a.Request.Binding || d.DeviceCoverage == nil || d.DeviceCoverage.Device != a.DeviceID ||
		!sameAdmission(d, a.Admission) || d.ValidUntil == nil || d.ValidUntil.Before(a.StartBefore) {
		return errors.Join(errControlDeferred, err)
	}
	return nil
}

func (s *DispatchStore) checkSendCandidate(tx *gorm.DB, r dispatchReservation) (Command, error) {
	a := r.Attempt
	var c Command
	if a.Request.Site == h.SiteMQTT {
		if err := checkUndecided(tx, a.Holder.BootID); err != nil {
			return c, err
		}
	}
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND status = ? AND dispatch_nonce = ? AND delivered_time IS NULL", a.CommandID, CommandSent.String(), a.WinningNonce).Take(&c).Error; err != nil || !sameCommand(c, r.Original) || a.PayloadHash != payloadHash(c) {
		return c, errors.Join(errControlDeferred, err)
	}
	now, err := rdb.WallNow(tx, time.Now)
	if err != nil || !a.StartBefore.After(now) {
		return c, errors.Join(errControlDeferred, err)
	}
	var eligible int64
	if err := s.API.dispatchCandidate(tx, c, now).
		Where("(batch_id IS NULL OR EXISTS (?))", s.API.liveBatch(tx.Statement.Context)).
		Where("NOT EXISTS (?)", replacementBlocksSend(tx, a.DeviceID, c)).
		Count(&eligible).Error; err != nil || eligible != 1 {
		return c, errors.Join(errControlDeferred, err)
	}
	return c, nil
}

func (s *DispatchStore) checkBegin(tx *gorm.DB, r dispatchReservation) error {
	c, err := s.checkSendCandidate(tx, r)
	if err != nil {
		return err
	}
	a := r.Attempt
	active := control.Activation{PolicyStamp: a.Request.Binding.Activation, Mode: control.ModeEnforce, Verified: true}
	row, err := s.API.dispatchAdmission(tx, &r.Original, active, &c)
	if err != nil {
		return err
	}
	d := row.Decision
	if !sameAdmission(d, a.Admission) || d.ValidUntil.Before(a.StartBefore) {
		return errControlDeferred
	}
	return nil
}

func (s *DispatchStore) GetDispatchAttempt(ctx context.Context, in h.Envelope[h.Binding]) (h.Envelope[h.Status], error) {
	var out h.Envelope[h.Status]
	b := in.Body
	err := s.locked(ctx, b, func(tx *gorm.DB, _ dispatchGate) error {
		r, err := storedAttempt(tx, b)
		if err != nil || in.Certificate.Producer != r.Attempt.Holder {
			return errors.Join(errControlDeferred, err)
		}
		if _, err := s.verify(tx, h.OpGetAttempt, "", in, expectHolder(r.Attempt)); err != nil {
			return err
		}
		out.Body, err = attemptStatus(tx, r)
		if err != nil {
			return err
		}
		_, err = s.Authority.Sign(ctx, b, h.OpStatus, r.Attempt.Holder, &out)
		return err
	})
	if err != nil {
		return h.Envelope[h.Status]{}, err
	}
	return out, nil
}

// SettleDispatch records the holder's own report. Once an indeterminate
// report is recorded or the holder is gone, recovery needs the reconciler.
func (s *DispatchStore) SettleDispatch(ctx context.Context, in h.Envelope[h.Settlement]) (h.Envelope[h.Status], error) {
	var out h.Envelope[h.Status]
	if err := s.settle(ctx, in, &out); err != nil {
		return h.Envelope[h.Status]{}, err
	}
	return out, nil
}

// settle commits the authenticated report under the gate lock. The local
// MQTT outbox can commit without depending on the ability to sign a reply.
func (s *DispatchStore) settle(ctx context.Context, in h.Envelope[h.Settlement], out *h.Envelope[h.Status]) error {
	report := in.Body
	if !report.Valid() {
		return errControlDeferred
	}
	next := h.AttemptState(report.Outcome)
	err := s.locked(ctx, report.Attempt.Request.Binding, func(tx *gorm.DB, _ dispatchGate) error {
		r, err := storedAttempt(tx, report.Attempt.Request.Binding)
		if err != nil || !sameAttempt(r.Attempt, report.Attempt) || in.Certificate.Producer != r.Attempt.Holder {
			return errors.Join(errControlDeferred, err)
		}
		b, phase := r.Attempt.Request.Binding, string(h.OpSettle)+"/"+string(next)
		want := expectHolder(r.Attempt)
		copy(want.SendHash[:], r.SendHash)
		digest, err := s.verify(tx, h.OpSettle, phase, in, want)
		if err != nil {
			return err
		}
		_, err = receiptAt(tx, b, phase)
		switch {
		case err == nil: // An exact replay, which verify matched.
		case !errors.Is(err, gorm.ErrRecordNotFound):
			return err
		default:
			switch r.State {
			case h.Reserved, h.NotSent:
				// CD may have revoked this attempt first. The holder's own
				// report that it never began agrees, so record it.
				if len(r.SendHash) != 0 || next != h.NotSent || report.SendHash != (h.Digest{}) {
					return errControlDeferred
				}
			case h.Unknown:
				if report.Attempt.Request.Site != h.SiteMQTT {
					return errControlDeferred
				}
				if _, err := receiptAt(tx, b, string(h.OpSettle)+"/"+string(h.Unknown)); !errors.Is(err, gorm.ErrRecordNotFound) {
					return errors.Join(errControlDeferred, err)
				}
				fallthrough
			case h.InFlight:
				if !bytes.Equal(r.SendHash, report.SendHash[:]) {
					return errControlDeferred
				}
			default:
				return errControlDeferred
			}
			if err := s.Authority.ProveSettlement(ctx, in, r.State); err != nil {
				return errors.Join(errControlDeferred, err)
			}
			if err := saveReceipt(tx, b, phase, r.Attempt.Holder, in, digest); err != nil {
				return err
			}
			if r.State != next {
				if err := s.discharge(tx, r, next, report.Rejected); err != nil {
					return err
				}
			}
			r.State = next
		}
		if out == nil {
			return nil
		}
		out.Body, err = attemptStatus(tx, r)
		if err != nil {
			return err
		}
		_, err = s.Authority.Sign(ctx, b, h.OpStatus, r.Attempt.Holder, out)
		return err
	})
	if err == nil {
		s.Authority.SettlementCommitted(report)
	}
	return err
}

// discharge ends an attempt, or leaves it UNKNOWN. Only a send that never
// reached a server returns the command. After a refusal it stays SENT under
// the same nonce for its failure answer, and its own timeout ends it if none
// comes.
func (s *DispatchStore) discharge(tx *gorm.DB, r dispatchReservation, next h.AttemptState, rejected bool) error {
	if err := transitionAttempt(tx, r, next, map[string]any{"rejected": rejected}); err != nil {
		return err
	}
	if next != h.NotSent || rejected {
		return nil
	}
	return s.repairCancelled(tx, r)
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
	if err != nil {
		return err
	}
	if !sameCommand(c, r.Original) || payloadHash(c) != r.Attempt.PayloadHash {
		// Not the command this attempt recorded: say so, never report a repair that did not happen.
		return errControlDeferred
	}
	updates := map[string]any{"status": r.Original.Status, "sent_time": nil}
	switch {
	case !live && r.Original.Status == CommandSent.String():
		// An earlier send did hand it out. Cancelling leaves a sent command alone, and
		// NOT_DELIVERED would say it is safe to send again.
		updates["sent_time"] = r.Original.SentTime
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

// deliveryOpen runs only for granting or spending a send right. Status
// and settlement must remain available when renewal stops.
func (s *DispatchStore) deliveryOpen(tx *gorm.DB, g dispatchGate) error {
	_, err := s.deliveryWindow(tx, g)
	return err
}

// Anchor the remaining lifetime before querying the database. Pool, query,
// commit and scheduler delays all spend it, even if the host clock is slow.
func (s *DispatchStore) deliveryWindow(tx *gorm.DB, g dispatchGate) (time.Time, error) {
	ctx := tenantWideReadContext(tx.Statement.Context)
	if !control.Enforced {
		return time.Time{}, controljournal.RequireDeliveryOpen(tx.WithContext(ctx), g.TenantId)
	}
	active, err := s.API.commandActivation(tx)
	if err != nil || !active.Verified || active.PolicyStamp != g.binding("").Activation {
		return time.Time{}, errControlDeferred
	}
	sampled := time.Now()
	now, err := rdb.WallNow(tx, time.Now)
	if err != nil {
		return time.Time{}, err
	}
	end, err := s.deliveryDeadline(ctx, g.binding(""), now)
	if err != nil {
		return time.Time{}, err
	}
	return releaseStartBy(sampled, now, end)
}

func releaseStartBy(sampled, dbNow, deadline time.Time) (time.Time, error) {
	until := sampled.Add(deadline.Sub(dbNow))
	if !time.Now().Before(until) {
		return time.Time{}, errControlDeferred
	}
	return until, nil
}

func (s *DispatchStore) deliveryDeadline(ctx context.Context, b h.Binding, now time.Time) (time.Time, error) {
	c, err := s.API.OwnerTransport.CurrentRelease(ctx, controljournal.CommandDelivery, s.API.RDB.EvidencePlacementOf(ctx), now)
	if err != nil || c.TenantId != b.Activation.Tenant || c.Epoch != b.Activation.Epoch || c.Revision != b.Activation.Revision ||
		c.Incarnation != b.Incarnation || c.PlacementEpoch != b.PlacementEpoch || c.PlacementGroup != b.PlacementGroup ||
		c.Floors.Command != b.CDErasureEpoch || c.Floors.Device != b.DMErasureEpoch {
		return time.Time{}, errControlDeferred
	}
	return c.Deadline, nil
}
