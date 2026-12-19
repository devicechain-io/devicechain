// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"bytes"
	"math"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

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

func (r journalRequest) queueReturn(tx *gorm.DB, in ControlRequest, hash []byte) error {
	queued, err := r.pending(tx)
	if err != nil {
		return err
	}
	if queued.AfterEpoch != 0 {
		if queued.RequestID == in.RequestID && !bytes.Equal(queued.RequestHash, hash) {
			return errActivationFenced
		}
		return nil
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

func (r journalRequest) startReturn(tx *gorm.DB, now time.Time) error {
	queued, err := r.pending(tx)
	if err != nil || queued.AfterEpoch == 0 {
		return err
	}
	next := journalRequest{TenantId: r.TenantId, Incarnation: r.Incarnation, Epoch: r.Epoch + 1,
		PlacementGroup: r.PlacementGroup, PlacementEpoch: r.PlacementEpoch, Revision: r.Revision + 1,
		ExpectedRevision: r.ExpectedRevision + 1, ExpectedEffectiveRevision: r.Revision, RequestID: queued.RequestID,
		RequestHash: queued.RequestHash, Actor: queued.Actor, Reason: queued.Reason, Target: control.ModeShadow,
		Phase: prepareActivation, ProofRound: 1, CreatedAt: now, UpdatedAt: now}
	if err := tx.Create(&next).Error; err != nil {
		return err
	}
	return next.event(tx, prepareActivation, now)
}
