// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"

	"github.com/devicechain-io/dc-microservice/core"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// A stopped boot is fenced indefinitely. A live process proves wire exit only
// for the exact request and reservation pairs observed before its drain.
type stoppedBoot struct {
	holder   h.Producer
	digest   h.Digest
	attempts [][]any
	decision string // an operator's decision, which the digest then covers
}

// An operator's decision proves nothing about delivery, so every send it ends
// counts as possibly delivered. None returns to the queue.
func (s stoppedBoot) ending() h.Disposition {
	if s.decision == "" {
		return h.Disposition{Kind: h.HolderStopped, DecisionHash: s.digest}
	}
	return h.Disposition{Kind: h.OperatorAssumed, DecisionID: s.decision, Quiescence: h.NodeOffOrIsolated, DecisionHash: s.digest}
}

// Release may change during renewal. Even SHADOW stores an explicit empty KeyID.
func heldBy(db *gorm.DB, p h.Producer) *gorm.DB {
	return db.Where("attempt::jsonb #>> '{Holder,Workload}' = ? AND attempt::jsonb #>> '{Holder,BootID}' = ?", p.Workload, p.BootID).
		Where("attempt::jsonb #>> '{Holder,PodUID}' = ? AND attempt::jsonb #>> '{Holder,KeyID}' = ?", p.PodUID, p.KeyID)
}

// SHADOW has a local row address and no signed request binding.
func (r dispatchReservation) receiptBinding() h.Binding {
	b := r.Attempt.Request.Binding
	if r.Attempt.Holder.Workload == shadowBrokerWorkload {
		b.Activation.Tenant, b.Incarnation = r.TenantId, r.Incarnation
		b.RequestID, b.GateSequence = r.RequestID, r.Sequence
	}
	return b
}

// endDispatches commits one tenant incarnation's batch. Repeat until more is
// false. A lost commit reply needs no cursor: only unresolved rows qualify.
// Only a permanently fenced boot may repeat with the same proof.
func (s *DispatchStore) endDispatches(ctx context.Context, b h.Binding, stopped stoppedBoot) (more bool, err error) {
	p := stopped.holder
	tenant, ok := core.TenantFromContext(ctx)
	shadow := p.Workload == shadowBrokerWorkload
	if !ok || core.IsSystemContext(ctx) || tenant == "" || b.Activation.Tenant != tenant || b.Incarnation == 0 ||
		p.BootID == "" || p.PodUID == "" || stopped.digest == (h.Digest{}) ||
		!shadow && (p.Workload != siteWorkload(h.SiteMQTT) || p.KeyID == "") {
		return false, errControlDeferred
	}
	ending := stopped.ending()
	end := func(tx *gorm.DB) error {
		var rows []dispatchReservation
		q := heldBy(unresolved(tx, tenant), p).Where("incarnation = ?", b.Incarnation)
		if stopped.attempts != nil {
			q = q.Where("(request_id, reservation_id) IN ?", stopped.attempts)
		}
		err := q.Clauses(clause.Locking{Strength: "UPDATE"}).Order("command_id").Limit(h.MaxPerTenant).Find(&rows).Error
		if err != nil {
			return err
		}
		for _, r := range rows {
			a := r.Attempt
			key := r.receiptBinding()
			next := h.HandedOff
			if shadow {
				// SHADOW publishes in IN_FLIGHT. Only use the local binding
				// for the conditional update, never persist it in the attempt.
				r.Attempt.Request.Binding = key
			} else {
				want := b
				want.RequestID, want.GateSequence = r.RequestID, r.Sequence
				if a.Request.Site != h.SiteMQTT || a.Request.Transport != h.MQTT || key != want {
					return errControlDeferred
				}
				// Only MQTT commits UNKNOWN before entering the wire call.
				if r.State != h.Unknown && stopped.decision == "" {
					next = h.NotSent
				}
			}
			if err := saveReceipt(tx, key, string(ending.Kind), a.Holder, ending, stopped.digest); err != nil {
				return err
			}
			if err := s.discharge(tx, r, next, false); err != nil {
				return err
			}
		}
		more = len(rows) == h.MaxPerTenant
		return nil
	}
	if shadow {
		// SHADOW predates the gate. Serialize with begins on the registry
		// and with settlement on the attempt rows.
		db := s.API.RDB.DB(ctx)
		err = db.Transaction(func(tx *gorm.DB) error {
			var boot shadowBoot
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
				Where("boot_id = ? AND pod_uid = ?", p.BootID, p.PodUID).Take(&boot).Error; err != nil {
				return errors.Join(errControlDeferred, err)
			}
			return end(tx)
		}, s.API.activationTx(db)...)
	} else {
		err = s.locked(ctx, b, func(tx *gorm.DB, _ dispatchGate) error { return end(tx) })
	}
	return more && err == nil, err
}
