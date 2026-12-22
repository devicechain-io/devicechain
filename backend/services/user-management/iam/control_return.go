// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/rdb"
	cr "github.com/devicechain-io/dc-user-management/internal/claimreadiness"
	"gorm.io/gorm"
)

var ErrControlReturnPending = errors.New("another control return is queued or open")

// maxShadowReceipts bounds the receipts one tenant keeps at one effective revision. Every
// fresh request ID would otherwise add a row until the tenant is purged. A no-op past the
// bound still completes; it keeps no receipt.
const maxShadowReceipts = 100

type shadowReceipt struct {
	TenantId    string `gorm:"primaryKey;size:128"`
	Incarnation uint   `gorm:"primaryKey;autoIncrement:false"`
	RequestID   string `gorm:"primaryKey;size:128"`
	RequestHash []byte
	Revision    int64
}

func (shadowReceipt) TableName() string { return "iam_control_shadow_receipts" }

// A return is accepted even while a previous operation owns the stage.
// Never tear down a partial commit or allocate a second open request.
type pendingReturn struct {
	TenantId      string `gorm:"primaryKey"`
	Incarnation   uint   `gorm:"primaryKey;autoIncrement:false"`
	AfterEpoch    int64  `gorm:"primaryKey;autoIncrement:false"`
	RequestID     string
	RequestHash   []byte
	Actor, Reason string
	CreatedAt     time.Time
}

func (pendingReturn) TableName() string { return "iam_control_activation_returns" }

func (r journalRequest) pending(db *gorm.DB) (pendingReturn, error) {
	var queued pendingReturn
	err := db.Where("tenant_id = ? AND incarnation = ? AND after_epoch = ?", r.TenantId, r.Incarnation, r.Epoch).Limit(1).Find(&queued).Error
	return queued, err
}

func (r journalRequest) queueReturn(tx *gorm.DB, in ControlRequest, p ControlAdmissionPolicyRevision, hash []byte, armed bool) error {
	queued, err := r.pending(tx)
	if err != nil {
		return err
	}
	if queued.AfterEpoch != 0 {
		// Matching retries have already passed through journalKey.replay.
		return ErrControlReturnPending
	}
	if !armed {
		return errOwnersNeeded
	}
	// The promoted return runs on this epoch's revisions, not the caller's, so a caller
	// that read an older policy is refused here.
	if !in.current(p) {
		return ErrControlAdmissionPolicyRevision
	}
	if r.Epoch == math.MaxInt64 || r.Revision == math.MaxInt64 {
		return errActivationFenced
	}
	now, err := rdb.WallNow(tx, time.Now)
	if err != nil {
		return err
	}
	return tx.Create(&pendingReturn{TenantId: r.TenantId, Incarnation: r.Incarnation, AfterEpoch: r.Epoch,
		RequestID: in.RequestID, RequestHash: hash, Actor: in.Actor, Reason: in.Reason, CreatedAt: now}).Error
}

func (r journalRequest) startReturn(tx *gorm.DB, now time.Time, p ControlAdmissionPolicyRevision) error {
	queued, err := r.pending(tx)
	if err != nil || queued.AfterEpoch == 0 {
		return err
	}
	effective := p.Revision + p.InstanceRevision
	if effective == math.MaxInt64 || r.Epoch == math.MaxInt64 {
		return errActivationFenced
	}
	next := journalRequest{TenantId: r.TenantId, Incarnation: r.Incarnation, Epoch: r.Epoch + 1,
		PlacementGroup: r.PlacementGroup, PlacementEpoch: r.PlacementEpoch, Revision: effective + 1,
		ExpectedRevision: p.Revision, ExpectedEffectiveRevision: effective, RequestID: queued.RequestID,
		RequestHash: queued.RequestHash, Actor: queued.Actor, Reason: queued.Reason, Target: control.ModeShadow,
		Phase: prepareActivation, ProofRound: 1, CreatedAt: now, UpdatedAt: now}
	if err := tx.Create(&next).Error; err != nil {
		return err
	}
	return next.event(tx, prepareActivation, now)
}

type deliveryAnswer struct {
	op              cj.DeliveryOperation
	request, answer []byte
}

// RELEASE remains open until both stores confirm delivery is clear. The
// immutable RELEASED receipts identify the two local bindings, including
// independent purge floors. An aborted request never replaces a release.
func (c *Coordinator) liftDelivery(ctx context.Context, row journalRequest, lease int64, census cr.Census) ([]deliveryAnswer, error) {
	var prior, current receipts
	var proof cj.ActivationProof
	err := c.withLeasedPlacement(ctx, row, lease, func(tx *gorm.DB, policy ControlAdmissionPolicyRevision, _ time.Time, place activationPlace) error {
		if !row.onPolicy(policy) {
			return errActivationFenced
		}
		var prev journalRequest
		if err := tx.Where("tenant_id = ? AND incarnation = ? AND epoch < ? AND phase = ?", row.TenantId, row.Incarnation, row.Epoch, completeActivation).Order("epoch DESC").Limit(1).Find(&prev).Error; err != nil {
			return err
		}
		// A return queued behind an aborted initial activation has no
		// preceding ENFORCE release and cannot have a delivery hold.
		if prev.Epoch == 0 || prev.Target == control.ModeShadow {
			return nil
		}
		if ok, err := prev.continuous(tx, place); err != nil || !ok || prev.Target != control.ModeEnforce || prev.FinishedAt == nil {
			return errActivationFenced
		}
		var hash []byte
		var err error
		prior, _, err = c.proofs(tx, prev)
		if err != nil {
			return err
		}
		current, hash, err = c.proofs(tx, row)
		if err != nil {
			return err
		}
		for _, set := range []receipts{prior, current} {
			if !set.complete(prepareActivation, census) || !set.complete(commitActivation, census) || !set.complete(ackActivation, census) || !set.complete(releaseActivation, census) {
				return errActivationFenced
			}
		}
		proof = row.proof(hash)
		return nil
	})
	if err != nil || prior == nil {
		return nil, err
	}

	var answers []deliveryAnswer
	for _, area := range []string{cj.DeviceManagement, cj.CommandDelivery} {
		target, err := c.resolveOwner(ctx, census, proof, area)
		if err != nil {
			return nil, err
		}
		slot := storeProof(area, cj.ReceiptReleased)
		back := current[slot].ActivationProof
		op := cj.DeliveryOperation{Held: prior[slot].ActivationBinding, Return: &back, Boot: target.Boot,
			Continuity: census.Continuity, Release: current[storeProof(cj.UserManagement, cj.ReceiptRelease)].Evidence}
		a, err := c.sendDelivery(ctx, op)
		if err != nil {
			return nil, err
		}
		answers = append(answers, a)
	}
	fresh := c.census(ctx, row.TenantId, row.Revision)
	if len(fresh.RecoveryBlockers()) != 0 {
		return nil, errActivationFenced
	}
	for _, a := range answers {
		area := a.op.Boot.Area
		live, err := c.resolveOwner(ctx, fresh, proof, area)
		if err != nil || live.Boot != a.op.Boot || !fresh.SameInventory(census, area) {
			return nil, errActivationFenced
		}
	}
	return answers, nil
}

// The request expires with the continuity it carries, which was dated by the
// database. This pod's clock may be slow enough to send an expired request.
func (c *Coordinator) sendDelivery(ctx context.Context, op cj.DeliveryOperation) (deliveryAnswer, error) {
	signed, err := c.keys.Verify(c.store.sys(ctx), cj.PurposeContinuity, op.Continuity)
	if err != nil {
		return deliveryAnswer{}, err
	}
	var statement cj.Continuity
	if err := json.Unmarshal(signed, &statement); err != nil {
		return deliveryAnswer{}, err
	}
	op.Deadline = statement.Deadline
	raw, err := op.Encode()
	if err != nil {
		return deliveryAnswer{}, err
	}
	request, err := c.keys.Sign(ctx, cj.PurposeActivationBinding, raw)
	if err != nil {
		return deliveryAnswer{}, err
	}
	answer, err := c.discovery.Deliver(ctx, op.Boot, bytes.Clone(request))
	if err != nil {
		return deliveryAnswer{}, err
	}
	return deliveryAnswer{op, request, answer}, nil
}
