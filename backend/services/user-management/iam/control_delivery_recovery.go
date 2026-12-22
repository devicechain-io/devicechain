// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	set, err := c.committedDelivery(tx, r)
	if err != nil {
		return err
	}
	pin := set[storeProof(cj.UserManagement, cj.ReceiptCensus)]
	floors, err := cr.PinnedFloors(tx, c.keys, pin)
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
		ProofRound: r.ProofRound, CensusHash: pin.CensusHash, DeviceFloor: floors.Device, CommandFloor: floors.Command,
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

// The phase and policy alone cannot establish COMMIT. Authenticate the
// original STAGED bindings against the signed floor pair, even on takeover.
// Discovery's undo probe is precommit only. A committed or released store
// checks the historical floor under its own lock when applying the hold.
func (c *Coordinator) committedDelivery(tx *gorm.DB, r journalRequest) (receipts, error) {
	if !r.committedEnforce() {
		return nil, errActivationFenced
	}
	var event activationEvent
	if err := tx.Where("tenant_id = ? AND incarnation = ? AND epoch = ? AND step = ? AND revision = ?",
		r.TenantId, r.Incarnation, r.Epoch, commitActivation, r.Revision).Take(&event).Error; err != nil {
		return nil, err
	}
	set, _, err := c.proofs(tx, r)
	if err != nil {
		return nil, err
	}
	if event.Actor != r.Actor || event.Reason != r.Reason || !set.complete(prepareActivation, cr.Census{}) {
		return nil, errActivationFenced
	}
	return set, nil
}

// Re-read under the request lease on both sides of the owner RPC. Compare
// every duplicated coordinate before using either acknowledgement slot.
func (c *Coordinator) lockedRecovery(tx *gorm.DB, r journalRequest, p ControlAdmissionPolicyRevision) (deliveryRecovery, receipts, error) {
	var d deliveryRecovery
	if !r.onPolicy(p) {
		return d, nil, ErrControlAdmissionPolicyRevision
	}
	if err := tx.Where("tenant_id = ? AND incarnation = ? AND epoch = ?", r.TenantId, r.Incarnation, r.Epoch).
		Clauses(clause.Locking{Strength: "UPDATE"}).Take(&d).Error; err != nil {
		return d, nil, err
	}
	set, err := c.committedDelivery(tx, r)
	if err != nil {
		return d, nil, err
	}
	if d.RequestID != r.RequestID || d.Target != r.Target || d.Revision != r.Revision ||
		d.PlacementGroup != r.PlacementGroup || d.PlacementEpoch != r.PlacementEpoch || d.ProofRound != r.ProofRound ||
		!bytes.Equal(d.CensusHash, set[storeProof(cj.UserManagement, cj.ReceiptCensus)].CensusHash) ||
		d.DeviceFloor != *set[storeProof(cj.DeviceManagement, cj.ReceiptStaged)].ErasureEpoch ||
		d.CommandFloor != *set[storeProof(cj.CommandDelivery, cj.ReceiptStaged)].ErasureEpoch {
		return d, nil, errActivationFenced
	}
	return d, set, nil
}

// holdAck returns one owner's stored acknowledgement and its column. Empty
// means outstanding: SQLite stores a nil slice as an empty blob, not NULL.
func (d deliveryRecovery) holdAck(area string) ([]byte, string) {
	if area == cj.CommandDelivery {
		return d.CommandHoldAck, "command_hold_ack"
	}
	return d.DeviceHoldAck, "device_hold_ack"
}

// Persist UM's attestation to the verified hold, separate from the activation
// receipt vocabulary. Its identity survives expiry of the boot endorsement.
func holdStatement(set receipts, area string) ([]byte, error) {
	return json.Marshal(struct {
		Owner        string
		DeliveryHold cj.ActivationProof
	}{area, set[storeProof(area, cj.ReceiptStaged)].ActivationProof})
}

func (c *Coordinator) resumeHolds(ctx context.Context, row journalRequest, lease int64) error {
	var pending error
	for _, area := range []string{cj.DeviceManagement, cj.CommandDelivery} {
		var d deliveryRecovery
		var set receipts
		err := c.withLeasedRequest(ctx, row, lease, func(tx *gorm.DB, p ControlAdmissionPolicyRevision, _ time.Time) error {
			var err error
			d, set, err = c.lockedRecovery(tx, row, p)
			return err
		})
		if err != nil {
			return err
		}
		ack, column := d.holdAck(area)
		statement, err := holdStatement(set, area)
		if err != nil {
			return err
		}
		if len(ack) != 0 {
			got, err := c.keys.Verify(c.store.sys(ctx), cj.PurposeStoredReceipt, ack)
			if err != nil || !bytes.Equal(got, statement) {
				return errActivationFenced
			}
			continue
		}

		// As for ABORT, reserve time for the peer even on timeout. A local
		// journal failure can mean loss of the lease and stops the pass.
		attempt, cancel := context.WithTimeout(ctx, 8*time.Second)
		a, err := c.collectHold(attempt, row, lease, set, area, d)
		cancel()
		if err != nil {
			pending = errors.Join(pending, fmt.Errorf("%s delivery hold: %w", area, err))
			continue
		}
		ack, err = c.keys.Sign(ctx, cj.PurposeStoredReceipt, statement)
		if err != nil {
			return err
		}
		err = c.withLeasedRequest(ctx, row, lease, func(tx *gorm.DB, p ControlAdmissionPolicyRevision, _ time.Time) error {
			current, proofs, err := c.lockedRecovery(tx, row, p)
			if err != nil {
				return err
			}
			want, err := holdStatement(proofs, area)
			if err != nil || !bytes.Equal(want, statement) {
				return errActivationFenced
			}
			// The recovery row lock may have waited past the lease or boot.
			now, err := rdb.WallNow(tx, time.Now)
			if err != nil {
				return err
			}
			if row.LeaseUntil == nil || !row.LeaseUntil.After(now) {
				return errActivationFenced
			}
			if _, err := a.op.VerifyAnswer(a.request, a.answer, c.keys.CollectorKeys(tx), now); err != nil {
				return err
			}
			// lockedRecovery holds the row lock, so this read decides the slot.
			if stored, _ := current.holdAck(area); len(stored) != 0 {
				return errActivationFenced
			}
			result := tx.Model(&current).UpdateColumn(column, ack)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return errActivationFenced
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return pending
}

func (c *Coordinator) collectHold(ctx context.Context, row journalRequest, lease int64, set receipts, area string, d deliveryRecovery) (deliveryAnswer, error) {
	v := c.census(ctx, row.TenantId, row.Revision)
	if !v.QualifiesHold(row.TenantId, area) {
		return deliveryAnswer{}, errOwnersNeeded
	}
	proof := row.proof(d.CensusHash)
	target, err := c.resolveOwner(ctx, v, proof, area)
	if err != nil {
		return deliveryAnswer{}, err
	}
	floors := cj.ErasureFloors{Device: d.DeviceFloor, Command: d.CommandFloor}
	statement, err := c.continuity(ctx, row, lease, proof, &floors)
	if err != nil {
		return deliveryAnswer{}, err
	}
	op := cj.DeliveryOperation{Held: set[storeProof(area, cj.ReceiptStaged)].ActivationBinding,
		Boot: target.Boot, Continuity: statement, Deadline: time.Now().UTC().Truncate(time.Microsecond).Add(cj.ContinuityLifetime)}
	a, err := c.sendDelivery(ctx, op)
	if err != nil {
		return deliveryAnswer{}, err
	}
	fresh := c.census(ctx, row.TenantId, row.Revision)
	if !fresh.QualifiesHold(row.TenantId, area) || !fresh.SameInventory(v, area) {
		return deliveryAnswer{}, errActivationFenced
	}
	live, err := c.resolveOwner(ctx, fresh, proof, area)
	if err != nil || live.Boot != op.Boot {
		return deliveryAnswer{}, errActivationFenced
	}
	db := c.store.sys(ctx)
	now, err := rdb.WallNow(db, time.Now)
	if err != nil {
		return deliveryAnswer{}, err
	}
	_, err = op.VerifyAnswer(a.request, a.answer, c.keys.CollectorKeys(db), now)
	return a, err
}
