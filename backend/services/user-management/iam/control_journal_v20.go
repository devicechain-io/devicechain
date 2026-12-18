// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/controljournal"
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
	err := db.Transaction(func(tx *gorm.DB) error {
		if err := key.lockTenant(tx); err != nil {
			return err
		}
		if err := key.request(tx).Select("epoch, request_hash").Take(&row).Error; err != nil {
			return err
		}
		if len(hash) != sha256.Size || !bytes.Equal(row.RequestHash, hash) {
			return errActivationFenced
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return row.Epoch, nil
}

// Generation zero acquires an unowned or expired lease. A renewal must
// present the live generation even if a pod has reacquired its own lease.
func claimJournalLease(db *gorm.DB, key journalKey, owner string, generation int64, ttl time.Duration) (int64, error) {
	if strings.TrimSpace(owner) == "" || generation < 0 || ttl < time.Microsecond {
		return 0, errActivationFenced
	}
	// A savepoint can roll back after returning the generation to a worker.
	if _, nested := db.Statement.ConnPool.(gorm.TxCommitter); nested {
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
	controljournal.ActivationReceipt
	EvidenceHash []byte
	CreatedAt    time.Time `gorm:"autoCreateTime:false"`
}

func (journalReceipt) TableName() string { return "iam_control_activation_receipts" }

// Persist an already verified envelope. Never rewrite evidence on retry.
// Signature verification and deciding whether a proof set authorizes release
// belong to the future coordinator. No served path calls this primitive.
func appendJournalReceipt(db *gorm.DB, worker string, generation int64, proof controljournal.ActivationReceipt) error {
	if generation <= 0 || worker == "" || !proof.ValidShape() {
		return errActivationFenced
	}
	// At repeatable read the snapshot can predate a lock wait and hide the
	// preceding writer's first receipt. A savepoint ignores isolation options.
	if _, nested := db.Statement.ConnPool.(gorm.TxCommitter); nested {
		return errActivationFenced
	}
	var opts *sql.TxOptions
	if db.Dialector.Name() == "postgres" {
		opts = &sql.TxOptions{Isolation: sql.LevelReadCommitted}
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
		// The request lock serializes the first receipt, regardless of producer.
		// Refuse even an identical retry if the round already has mixed evidence.
		var conflicts int64
		err = tx.Model(&journalReceipt{}).
			Where("tenant_id = ? AND incarnation = ? AND epoch = ? AND proof_round = ?", proof.TenantId, proof.Incarnation, proof.Epoch, proof.ProofRound).
			Where("census_hash <> ?", proof.CensusHash).Count(&conflicts).Error
		if err != nil {
			return err
		}
		if conflicts != 0 {
			return errActivationFenced
		}
		digest := sha256.Sum256(proof.Evidence)
		receipt := journalReceipt{ActivationReceipt: proof, EvidenceHash: digest[:], CreatedAt: now}
		out := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&receipt)
		if out.Error != nil || out.RowsAffected == 1 {
			return out.Error
		}
		// Compare every immutable column. Struct predicates omit zero values.
		var count int64
		// Bind binary values as scalars. GORM expands slices in map filters
		// into IN lists, so only use the map for nullable columns.
		err = tx.Model(&journalReceipt{}).
			Where("tenant_id = ? AND incarnation = ? AND request_id = ?", proof.TenantId, proof.Incarnation, proof.RequestID).
			Where("epoch = ? AND revision = ? AND target = ? AND proof_round = ?", proof.Epoch, proof.Revision, proof.Target, proof.ProofRound).
			Where("placement_group = ? AND placement_epoch = ?", proof.PlacementGroup, proof.PlacementEpoch).
			Where("owner = ? AND kind = ? AND subject = ?", proof.Owner, proof.Kind, proof.Subject).
			Where("census_hash = ? AND evidence_hash = ? AND evidence = ?", proof.CensusHash, digest[:], proof.Evidence).
			Where("observed_at = ?", proof.ObservedAt).
			Where(map[string]any{"erasure_epoch": proof.ErasureEpoch, "valid_until": proof.ValidUntil}).
			Count(&count).Error
		if err != nil {
			return err
		}
		if count != 1 {
			return errActivationFenced
		}
		return nil
	}, opts)
}
