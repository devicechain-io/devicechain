// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"errors"
	"math"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	cr "github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"gorm.io/gorm"
)

func (c *Coordinator) Status(ctx context.Context, tenant string) (*ControlStatus, error) {
	return c.status(ctx, journalKey{tenant: tenant})
}

func (c *Coordinator) status(ctx context.Context, key journalKey) (*ControlStatus, error) {
	return c.liveStatus(ctx, key, nil)
}

func (c *Coordinator) liveStatus(ctx context.Context, key journalKey, census *cr.Census) (*ControlStatus, error) {
	var release journalRequest
	out, err := c.storedStatus(ctx, key, &release)
	if err != nil || out == nil || !out.Active {
		return out, err
	}
	// Active requires live participation. Qualify outside the snapshot
	// and keep the observation local to this response.
	if InSnapshot(ctx) {
		return nil, ErrOutsideSnapshot
	}
	v := c.census(ctx, release.TenantId, release.Revision)
	if err := c.pinCommitted(c.store.sys(ctx), release, &v); err != nil {
		return nil, err
	}
	// Only the background review records a loss. A read makes the same judgement and
	// remembers nothing. Where the review would ask again, the stored state stands.
	judge := *c
	if census == nil {
		judge.losses = nil
	} else {
		*census = v
	}
	reason, err := judge.backgroundDeliveryLoss(ctx, v, release)
	if census == nil && errors.Is(err, errActivationFenced) {
		reason, err = "", nil
	}
	if err != nil {
		return nil, err
	}
	if census != nil && reason != "" {
		if err := c.fenceRelease(ctx, release, reason); err != nil {
			return nil, err
		}
	}
	// A return, purge or concurrent fence may have won during discovery.
	var current journalRequest
	out, err = c.storedStatus(ctx, key, &current)
	if err != nil || out == nil || !out.Active {
		return out, err
	}
	if current.key() != release.key() || current.Epoch != release.Epoch {
		return nil, errActivationFenced
	}
	if reason != "" {
		out.Active, out.Fenced, out.Effective = false, true, control.ModeShadow
		out.Blockers = append(out.Blockers, cj.ReadinessBlocker{Area: cj.UserManagement, Code: reason})
	}
	return out, nil
}

func (c *Coordinator) storedStatus(ctx context.Context, key journalKey, release *journalRequest) (*ControlStatus, error) {
	var out *ControlStatus
	err := c.store.ReadSnapshot(ctx, func(ctx context.Context) error {
		t, err := c.store.TenantByToken(ctx, key.tenant)
		if err != nil {
			return err
		}
		if t.PurgeState.Deleted() || key.incarnation != 0 && key.incarnation != t.ID {
			return errActivationFenced
		}
		defer func() {
			if out != nil {
				out.Incarnation = t.ID
			}
		}()
		db := c.store.sys(ctx)
		var recovery *ControlStatus
		if !c.recoveryArmed() {
			recovery, err = c.recoveryStatus(ctx, db, t)
			if err != nil || recovery != nil && key.id == "" {
				out = recovery
				return err
			}
		}
		var row journalRequest
		q := db.Where("tenant_id = ? AND incarnation = ?", key.tenant, t.ID)
		if key.id == "" {
			err = q.Order("epoch DESC").Take(&row).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
		} else {
			err = key.request(db).Take(&row).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				var receipt shadowReceipt
				err = key.byID(db).Take(&receipt).Error
				if err == nil {
					out = &ControlStatus{Tenant: key.tenant, RequestID: key.id, Phase: completeActivation,
						Target: control.ModeShadow, Effective: control.ModeShadow, Revision: receipt.Revision}
					return nil
				}
				if !errors.Is(err, gorm.ErrRecordNotFound) {
					return err
				}
				// Promotion creates the successor atomically. A return can
				// also wait behind a fenced, already completed release.
				err = q.Order("epoch DESC").Take(&row).Error
			}
		}
		if err != nil {
			return err
		}
		policy, err := c.store.ControlAdmissionPolicy(ctx, key.tenant)
		if err != nil {
			return err
		}
		// Such an operation cannot finish, and neither can a return that waits behind it.
		stopped := row.policyBlockers(policy)
		var set receipts
		if recovery == nil {
			set, _, err = c.proofs(db, row)
			if err != nil {
				return err
			}
		}
		aborting := set.has(cj.UserManagement, cj.ReceiptAbort)
		if aborting {
			stopped = nil
			for _, need := range required(abortingActivation, cr.Census{}) {
				if !set.has(need.Owner, need.Kind) {
					stopped = append(stopped, cj.ReadinessBlocker{Area: need.Owner, Code: "ABORT_READBACK_PENDING"})
				}
			}
		}
		// Resume, ABORT and every later step refuse an open request whose route is lost, so name
		// the cause rather than leave the operation looking merely slow. A queued return waits
		// behind the same request and shows the same blocker.
		if recovery == nil && row.FinishedAt == nil {
			lost, err := c.placementLost(ctx, db, key.tenant, row)
			if err != nil {
				return err
			}
			if lost {
				stopped = append(stopped, placementChangedBlocker)
			}
		}
		if recovery == nil && !aborting && row.releasesClaims(policy) {
			// Only device-management knows whether the claims changed since.
			var confirmed int64
			if err := row.confirmations(db).Count(&confirmed).Error; err != nil {
				return err
			}
			if confirmed == 0 {
				stopped = append(stopped, claimsUnconfirmedBlocker)
			}
		}
		source := row
		if row.Phase == abortedActivation && row.Target == control.ModeShadow && policy.Requested == control.ModeEnforce {
			source = journalRequest{}
			if err := db.Where("tenant_id = ? AND incarnation = ? AND epoch < ? AND phase <> ?", key.tenant, t.ID, row.Epoch, abortedActivation).
				Order("epoch DESC").Limit(1).Find(&source).Error; err != nil {
				return err
			}
		}
		held, err := source.deliveryFenced(db)
		if err != nil {
			return err
		}
		if held {
			stopped = append(stopped, deliveryRecoveryBlocker)
		}
		effective := control.ModeShadow
		if held && source.Phase == completeActivation && source.Target == control.ModeEnforce && policy.Requested == control.ModeEnforce {
			effective = control.ModeEnforce
		}
		// The tenant view must expose an outstanding decision. A retry of
		// the queued ID still returns its own status.
		showQueue := key.id == "" && !aborting || key.id != "" && row.RequestID != key.id
		if (showQueue && row.Target == control.ModeEnforce && row.FinishedAt == nil) || (held && key.id != row.RequestID) {
			pending, err := row.pending(db)
			if err != nil {
				return err
			}
			if pending.AfterEpoch != 0 && (key.id == "" || pending.RequestID == key.id) {
				// Only an estimate until promotion inserts the successor: a v1.18
				// policy write can still move it, even once the earlier decision is known.
				base := row.Revision
				if !row.beforeCommit() || aborting {
					if policy.InstanceRevision >= math.MaxInt64-policy.Revision {
						return errActivationFenced
					}
					base = policy.InstanceRevision + policy.Revision
				}
				out = &ControlStatus{Tenant: key.tenant, RequestID: pending.RequestID, Target: control.ModeShadow, Effective: effective, Phase: "QUEUED", Revision: base + 1, RevisionProvisional: true, Fenced: true, Blockers: stopped}
				if recovery != nil {
					out.Phase, out.Blockers = recoveryRequired, recovery.Blockers
				}
				return nil
			}
		}
		if key.id != "" && row.RequestID != key.id {
			return gorm.ErrRecordNotFound
		}
		if recovery != nil {
			recovery.RequestID, recovery.Target = row.RequestID, row.Target
			recovery.Epoch, recovery.Revision = row.Epoch, row.Revision
			out = recovery
			return nil
		}
		status := &ControlStatus{Tenant: key.tenant, RequestID: row.RequestID, Phase: row.Phase, Target: row.Target,
			Epoch: row.Epoch, Revision: row.Revision, Effective: effective, Fenced: row.Phase != completeActivation, Blockers: stopped}
		out = status
		if aborting {
			if row.FinishedAt == nil {
				status.Phase = abortingActivation
				return nil
			}
			status.Fenced = policy.Requested == control.ModeEnforce
			if !status.Fenced || row.Target != control.ModeShadow {
				return nil
			}
			// Keep the cancelled request's identity and ACK fields. Only
			// effective mode can come from the previous release.
			if source.Phase != completeActivation || source.Target != control.ModeEnforce {
				return nil
			}
			row = source
			set, _, err = c.proofs(db, row)
			if err != nil {
				return err
			}
		} else {
			status.DeviceAck = set.has(cj.DeviceManagement, cj.ReceiptAck)
			status.CommandAck = set.has(cj.CommandDelivery, cj.ReceiptAck)
			if row.Phase != completeActivation || row.Target != control.ModeEnforce {
				return nil
			}
		}
		status.Fenced = true
		if held || !c.recoveryArmed() || row.FinishedAt == nil || !t.Enabled || policy.Requested != control.ModeEnforce ||
			policy.Revision != row.ExpectedRevision+1 || policy.InstanceRevision != row.Revision-policy.Revision ||
			!set.complete(commitActivation, cr.Census{}) || !set.has(cj.UserManagement, cj.ReceiptRelease) ||
			!set.complete(releaseActivation, cr.Census{}) {
			return nil
		}
		// No later stage may supersede this release. Only a verified
		// restoration with both signed readbacks leaves it in force.
		var later []journalRequest
		if err := db.Where("tenant_id = ? AND incarnation = ? AND epoch > ?", key.tenant, t.ID, row.Epoch).Order("epoch DESC").Find(&later).Error; err != nil {
			return err
		}
		for _, undo := range later {
			if undo.Phase != abortedActivation || undo.FinishedAt == nil || undo.Target != control.ModeShadow {
				return nil
			}
			if _, _, err := c.proofs(db, undo); err != nil {
				return err
			}
		}
		// The release and every restoration after it must sit on one unbroken interval of the
		// route the tenant has now. The same group today does not prove the tenant never left it.
		lost, err := c.placementLost(ctx, db, key.tenant, append([]journalRequest{row}, later...)...)
		if err != nil {
			return err
		}
		if lost {
			status.Blockers = append(status.Blockers, placementChangedBlocker)
			return nil
		}
		*release = row
		status.Active, status.Fenced, status.Effective, status.governing = true, false, control.ModeEnforce, row.Epoch
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

var deliveryRecoveryBlocker = cj.ReadinessBlocker{Area: cj.UserManagement, Code: recoveryRequired}

// placementChangedBlocker names an operation whose pinned route was lost: the tenant moved, or
// no placement history covers the pin. Nothing in user-management can restore that continuity.
var placementChangedBlocker = cj.ReadinessBlocker{Area: cj.UserManagement, Code: "PLACEMENT_CHANGED"}

// placementLost reports whether any of the requests has lost continuity with the tenant's route
// as this read sees it. Missing history counts as lost.
func (c *Coordinator) placementLost(ctx context.Context, db *gorm.DB, tenant string, rows ...journalRequest) (bool, error) {
	place, err := c.store.activationPlacement(ctx, db, tenant)
	if err != nil {
		return false, err
	}
	for _, r := range rows {
		ok, err := r.continuous(db, place)
		if err != nil {
			return false, err
		}
		if !ok {
			return true, nil
		}
	}
	return false, nil
}

// recoveryStatus reports a tenant whose state only the owning services can move on, or nil.
// It claims no acknowledgement: this build does not check the stored receipts.
func (c *Coordinator) recoveryStatus(ctx context.Context, db *gorm.DB, t *Tenant) (*ControlStatus, error) {
	var last journalRequest
	if err := db.Where("tenant_id = ? AND incarnation = ?", t.Token, t.ID).Order("epoch DESC").Limit(1).Find(&last).Error; err != nil {
		return nil, err
	}
	policy, err := c.store.ControlAdmissionPolicy(ctx, t.Token)
	if err != nil || !last.needsOwners(policy.Requested) {
		return nil, err
	}
	target, revision := last.Target, last.Revision
	if last.Epoch == 0 {
		target, revision = policy.Requested, policy.Revision+policy.InstanceRevision
	}
	return &ControlStatus{Tenant: t.Token, RequestID: last.RequestID, Phase: recoveryRequired, Target: target, Effective: control.ModeShadow,
		Epoch: last.Epoch, Revision: revision, Fenced: true, Blockers: last.recoveryBlockers(policy)}, nil
}

func (r journalRequest) policyBlockers(p ControlAdmissionPolicyRevision) []cj.ReadinessBlocker {
	if r.Epoch == 0 || r.FinishedAt != nil || r.onPolicy(p) {
		return nil
	}
	return []cj.ReadinessBlocker{{Area: cj.UserManagement, Code: "POLICY_CHANGED"}}
}

func (r journalRequest) recoveryBlockers(p ControlAdmissionPolicyRevision) []cj.ReadinessBlocker {
	return append([]cj.ReadinessBlocker{{Area: cj.UserManagement, Code: recoveryRequired}}, r.policyBlockers(p)...)
}
