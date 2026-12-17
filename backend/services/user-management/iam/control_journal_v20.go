// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Private storage primitives only. A request identity is not a policy
// stamp, and ownership of a lease grants no authority to activate.
type journalKey struct {
	tenant      string
	incarnation uint
	id          string
}

// Only the request fields used by replay and lease ownership. Keep the
// tenant column on the model even for projections of an individual field.
type journalRequest struct {
	TenantId        string `gorm:"primaryKey"`
	Incarnation     uint   `gorm:"primaryKey;autoIncrement:false"`
	RequestID       string `gorm:"primaryKey"`
	Epoch           int64
	RequestHash     []byte
	LeaseOwner      string
	LeaseUntil      *time.Time
	LeaseGeneration int64
}

func (journalRequest) TableName() string { return "iam_control_activation_requests" }

func (k journalKey) request(db *gorm.DB) *gorm.DB {
	return db.Model(&journalRequest{}).
		Where("tenant_id = ? AND incarnation = ? AND request_id = ?", k.tenant, k.incarnation, k.id)
}

func (k journalKey) lockTenant(tx *gorm.DB) error {
	id, err := lockControlTenant(tx, k.tenant)
	if err != nil {
		return err
	}
	if id != k.incarnation {
		return errActivationFenced
	}
	return rdb.ReadFenceIfEnforced(tx.Statement.Context, tx, k.tenant)
}

// Look up the original epoch before comparing the caller's expected
// revision, which may have been advanced by this very operation.
func replayJournalRequest(db *gorm.DB, key journalKey, hash []byte) (int64, error) {
	var row journalRequest
	if err := key.request(db).Select("epoch, request_hash").Take(&row).Error; err != nil {
		return 0, err
	}
	if len(hash) != 32 || !bytes.Equal(row.RequestHash, hash) {
		return 0, errActivationFenced
	}
	return row.Epoch, nil
}

// Generation zero acquires an unowned or expired lease. A renewal must
// present the live generation even if a pod has reacquired its own lease.
func claimJournalLease(db *gorm.DB, key journalKey, owner string, generation int64, ttl time.Duration) (int64, error) {
	if strings.TrimSpace(owner) == "" || generation < 0 || ttl < time.Microsecond {
		return 0, errActivationFenced
	}
	var next int64
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := key.lockTenant(tx); err != nil {
			return err
		}
		var row journalRequest
		err := key.request(tx).Select("lease_owner, lease_until, lease_generation").
			Where("finished_at IS NULL").Clauses(clause.Locking{Strength: "UPDATE"}).Take(&row).Error
		if err != nil {
			return err
		}
		now, err := rdb.WallNow(tx, time.Now)
		if err != nil {
			return err
		}
		live := row.LeaseUntil != nil && row.LeaseUntil.After(now)
		next = row.LeaseGeneration
		if generation == 0 {
			if live || next == math.MaxInt64 {
				return errActivationFenced
			}
			next++
		} else if !live || row.LeaseOwner != owner || generation != row.LeaseGeneration {
			return errActivationFenced
		}
		result := key.request(tx).Where("finished_at IS NULL AND lease_generation = ?", row.LeaseGeneration).
			UpdateColumns(map[string]any{"lease_owner": owner, "lease_generation": next, "lease_until": now.Add(ttl), "updated_at": now})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return errActivationFenced
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return next, nil
}

type journalReceipt struct {
	TenantId                           string `gorm:"primaryKey"`
	Incarnation                        uint   `gorm:"primaryKey;autoIncrement:false"`
	Epoch                              int64  `gorm:"primaryKey;autoIncrement:false"`
	ProofRound                         int64  `gorm:"primaryKey;autoIncrement:false"`
	Owner                              string `gorm:"primaryKey"`
	Kind                               string `gorm:"primaryKey"`
	Subject                            string `gorm:"primaryKey"`
	PlacementGroup                     int32
	PlacementEpoch, Revision           int64
	RequestID, Target                  string
	ErasureEpoch                       *int64
	CensusHash, EvidenceHash, Evidence []byte
	ObservedAt                         time.Time
	ValidUntil                         *time.Time
	CreatedAt                          time.Time `gorm:"autoCreateTime:false"`
}

func (journalReceipt) TableName() string { return "iam_control_activation_receipts" }

// Persist an already verified envelope. Never rewrite evidence on retry.
// Signature verification and deciding whether a proof set authorizes release
// belong to the future coordinator. No served path calls this primitive.
func appendJournalReceipt(db *gorm.DB, worker string, generation int64, proof journalReceipt) error {
	if generation <= 0 || worker == "" || len(proof.Evidence) == 0 || len(proof.Evidence) > 65536 {
		return errActivationFenced
	}
	key := journalKey{proof.TenantId, proof.Incarnation, proof.RequestID}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := key.lockTenant(tx); err != nil {
			return err
		}
		var row journalRequest
		err := key.request(tx).Select("lease_until").
			Where("finished_at IS NULL AND lease_owner = ? AND lease_generation = ?", worker, generation).
			Where("epoch = ? AND revision = ? AND target = ? AND proof_round = ?", proof.Epoch, proof.Revision, proof.Target, proof.ProofRound).
			Where("placement_group = ? AND placement_epoch = ?", proof.PlacementGroup, proof.PlacementEpoch).
			Clauses(clause.Locking{Strength: "UPDATE"}).Take(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return errActivationFenced
		}
		if err != nil {
			return err
		}
		now, err := rdb.WallNow(tx, time.Now)
		if err != nil {
			return err
		}
		if row.LeaseUntil == nil || !row.LeaseUntil.After(now) || (proof.ValidUntil != nil && !proof.ValidUntil.After(now)) {
			return errActivationFenced
		}
		digest := sha256.Sum256(proof.Evidence)
		proof.EvidenceHash, proof.CreatedAt = digest[:], now
		out := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&proof)
		if out.Error != nil || out.RowsAffected == 1 {
			return out.Error
		}
		// Include zero placement and NULL erasure/expiry explicitly. Only
		// the local insertion time may differ from a previous delivery.
		var count int64
		proof.CreatedAt = time.Time{}
		err = tx.Model(&journalReceipt{}).Where(&proof).Where(map[string]any{
			"placement_group": proof.PlacementGroup, "placement_epoch": proof.PlacementEpoch,
			"erasure_epoch": proof.ErasureEpoch, "valid_until": proof.ValidUntil,
		}).Count(&count).Error
		if err != nil {
			return err
		}
		if count != 1 {
			return errActivationFenced
		}
		return nil
	})
}
