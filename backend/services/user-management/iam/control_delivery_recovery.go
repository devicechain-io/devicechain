// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/rdb"
	cr "github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// A committed ENFORCE can only finish forward. The first loss fixes the
// decision and both historical bindings. A new census cannot clear it.
type deliveryRecovery struct {
	TenantId                      string `gorm:"primaryKey"`
	Incarnation                   uint   `gorm:"primaryKey;autoIncrement:false"`
	Epoch                         int64  `gorm:"primaryKey;autoIncrement:false"`
	RequestID                     string
	Target                        control.Mode
	Revision                      int64
	PlacementGroup                int32
	PlacementEpoch, ProofRound    int64
	CensusHash                    []byte
	DeviceFloor, CommandFloor     int64
	Reason                        string
	CreatedAt                     time.Time
	DeviceHoldAck, CommandHoldAck []byte
}

func (deliveryRecovery) TableName() string { return "iam_control_delivery_recovery" }

func (r journalRequest) committedEnforce() bool {
	return r.Target == control.ModeEnforce && (r.Phase == commitActivation || r.Phase == ackActivation ||
		r.Phase == releaseActivation || r.Phase == completeActivation)
}

func deliveryLoss(v cr.Census, tenant string) string {
	if len(v.RecoveryBlockers()) != 0 {
		return "PARTICIPATION_LOST"
	}
	if len(v.RouteBlockers(tenant)) != 0 {
		return "EXCLUSION_LOST"
	}
	return ""
}

func (r journalRequest) deliveryFenced(db *gorm.DB) (bool, error) {
	if !r.committedEnforce() {
		return false, nil
	}
	var n int64
	err := db.Model(&deliveryRecovery{}).Where("tenant_id = ? AND incarnation = ? AND epoch = ?", r.TenantId, r.Incarnation, r.Epoch).Count(&n).Error
	return n != 0, err
}

// Called under the tenant, policy, placement and request locks. Authenticate
// the frozen proof, never the replacement census, and require the matching
// global decision. Commit this transaction before returning a refusal.
func (c *Coordinator) recordDeliveryLoss(tx *gorm.DB, r journalRequest, reason string) error {
	if !r.committedEnforce() || !c.armed() {
		return errActivationFenced
	}
	if held, err := r.deliveryFenced(tx); err != nil || held {
		return err
	}
	var event activationEvent
	if err := tx.Where("tenant_id = ? AND incarnation = ? AND epoch = ? AND step = ? AND revision = ?",
		r.TenantId, r.Incarnation, r.Epoch, commitActivation, r.Revision).Take(&event).Error; err != nil {
		return err
	}
	set, hash, err := c.proofs(tx, r)
	if err != nil {
		return err
	}
	if !set.complete(prepareActivation, cr.Census{}) {
		return errActivationFenced
	}
	floors, err := cr.PinnedFloors(tx, c.keys, set[storeProof(cj.UserManagement, cj.ReceiptCensus)])
	if err != nil {
		return err
	}
	now, err := rdb.WallNow(tx, time.Now)
	if err != nil {
		return err
	}
	if err := tx.Create(&deliveryRecovery{
		TenantId: r.TenantId, Incarnation: r.Incarnation, Epoch: r.Epoch, RequestID: r.RequestID, Target: r.Target,
		Revision: r.Revision, PlacementGroup: r.PlacementGroup, PlacementEpoch: r.PlacementEpoch,
		ProofRound: r.ProofRound, CensusHash: hash, DeviceFloor: floors.Device, CommandFloor: floors.Command,
		Reason: reason, CreatedAt: now,
	}).Error; err != nil {
		return err
	}
	// A return request can discover loss while another worker is collecting.
	// Invalidate that lease so no late receipt or transition can be accepted.
	if r.FinishedAt == nil {
		return r.key().request(tx).UpdateColumns(map[string]any{"lease_owner": nil, "lease_until": nil}).Error
	}
	return nil
}

// A cancelled return can leave an earlier release in force. Bind the
// decision to the release, not the cancelled operation.
func governingActivation(tx *gorm.DB, tenant string, incarnation uint) (journalRequest, error) {
	var row journalRequest
	err := tx.Where("tenant_id = ? AND incarnation = ? AND phase <> ?", tenant, incarnation, abortedActivation).
		Order("epoch DESC").Clauses(clause.Locking{Strength: "UPDATE"}).Take(&row).Error
	return row, err
}

// An already released activation has no worker lease. Recheck its identity
// under the admission locks after the out-of-transaction scan.
func (c *Coordinator) fenceRelease(ctx context.Context, release journalRequest, reason string) error {
	return c.store.advanceActivation(ctx, release.key(), func(tx *gorm.DB, p ControlAdmissionPolicyRevision, place activationPlace) error {
		r, err := governingActivation(tx, release.TenantId, release.Incarnation)
		if err != nil {
			return err
		}
		if r.proof(nil).ActivationBinding != release.proof(nil).ActivationBinding || r.ProofRound != release.ProofRound ||
			r.Phase != completeActivation || !r.onPolicy(p) {
			return errActivationFenced
		}
		return c.recordDeliveryLoss(tx, r, reason)
	})
}
