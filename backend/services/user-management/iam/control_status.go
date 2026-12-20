// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"errors"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"gorm.io/gorm"
)

func (c *Coordinator) Status(ctx context.Context, tenant string) (*ControlStatus, error) {
	return c.status(ctx, journalKey{tenant: tenant})
}

func (c *Coordinator) status(ctx context.Context, key journalKey) (*ControlStatus, error) {
	var out *ControlStatus
	err := c.store.ReadSnapshot(ctx, func(ctx context.Context) error {
		t, err := c.store.TenantByToken(ctx, key.tenant)
		if err != nil {
			return err
		}
		if t.PurgeState.Deleted() || key.incarnation != 0 && key.incarnation != t.ID {
			return errActivationFenced
		}
		db := c.store.sys(ctx)
		var recovery *ControlStatus
		if !c.armed() {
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
				// Promotion creates the next epoch atomically. In this snapshot
				// only the open activation can still have our queued return.
				err = q.Where("finished_at IS NULL AND target = ?", control.ModeEnforce).Take(&row).Error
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
		if (key.id == "" || row.RequestID != key.id) && row.Target == control.ModeEnforce && row.FinishedAt == nil {
			pending, err := row.pending(db)
			if err != nil {
				return err
			}
			if pending.AfterEpoch != 0 && (key.id == "" || pending.RequestID == key.id) {
				out = &ControlStatus{Tenant: key.tenant, RequestID: pending.RequestID, Target: control.ModeShadow, Effective: control.ModeShadow, Phase: "QUEUED", Revision: row.Revision + 1, Fenced: true, Blockers: stopped}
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
			Epoch: row.Epoch, Revision: row.Revision, Effective: control.ModeShadow, Fenced: row.Phase != completeActivation, Blockers: stopped}
		out = status
		set, _, err := c.proofs(db, row)
		if err != nil {
			return err
		}
		status.DeviceAck = set.has(cj.DeviceManagement, cj.ReceiptAck)
		status.CommandAck = set.has(cj.CommandDelivery, cj.ReceiptAck)
		if row.Phase != completeActivation || row.Target != control.ModeEnforce {
			return nil
		}
		status.Fenced = true
		if !c.armed() || row.FinishedAt == nil || !t.Enabled || policy.Requested != control.ModeEnforce ||
			policy.Revision != row.ExpectedRevision+1 || policy.InstanceRevision != row.Revision-policy.Revision ||
			!status.DeviceAck || !status.CommandAck || !set.has(cj.UserManagement, cj.ReceiptRelease) ||
			!set.has(cj.DeviceManagement, cj.ReceiptReleased) || !set.has(cj.CommandDelivery, cj.ReceiptReleased) {
			return nil
		}
		var later int64
		if err := db.Model(&journalRequest{}).Where("tenant_id = ? AND incarnation = ? AND epoch > ?", key.tenant, t.ID, row.Epoch).Count(&later).Error; err != nil {
			return err
		}
		if later != 0 {
			return nil
		}
		// A placement change invalidates even a complete set of old receipts.
		// The repeatable read already fixes this snapshot, so avoid FOR SHARE.
		if c.store.db.Microservice != nil {
			var cfg PartitionConfig
			if err := db.First(&cfg, partitionConfigID).Error; err != nil {
				return err
			}
			if cfg.Generation != row.PlacementEpoch {
				return nil
			}
		}
		status.Active, status.Fenced, status.Effective = true, false, control.ModeEnforce
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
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
