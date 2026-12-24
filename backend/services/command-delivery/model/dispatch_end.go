// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/devicechain-io/dc-microservice/core"
	h "github.com/devicechain-io/dc-microservice/handoff"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// stoppedBoot is local evidence for one exact process. Only the future
// verifier constructs it after excluding further writes on all its connections.
type stoppedBoot struct {
	holder h.Producer
	digest h.Digest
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
// The caller keeps the boot fenced across batches and tenant passes.
func (s *DispatchStore) endDispatches(ctx context.Context, b h.Binding, stopped stoppedBoot) (more bool, err error) {
	p := stopped.holder
	tenant, ok := core.TenantFromContext(ctx)
	shadow := p.Workload == shadowBrokerWorkload
	if !ok || core.IsSystemContext(ctx) || tenant == "" || b.Activation.Tenant != tenant || b.Incarnation == 0 ||
		p.BootID == "" || p.PodUID == "" || stopped.digest == (h.Digest{}) || !shadow && p.Workload != siteWorkload(h.SiteMQTT) {
		return false, errControlDeferred
	}
	holder, err := json.Marshal(p)
	if err != nil {
		return false, err
	}
	end := func(tx *gorm.DB) error {
		var rows []dispatchReservation
		err := unresolved(tx, tenant).Where("incarnation = ? AND attempt::jsonb -> 'Holder' = ?::jsonb", b.Incarnation, string(holder)).
			Clauses(clause.Locking{Strength: "UPDATE"}).Order("command_id").Limit(h.MaxPerTenant).Find(&rows).Error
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
				if r.State != h.Unknown {
					next = h.NotSent
				}
			}
			if err := saveReceipt(tx, key, string(h.HolderStopped), p, next, stopped.digest); err != nil {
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
