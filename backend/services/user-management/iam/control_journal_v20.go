// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package iam

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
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

// The operation is immutable except for phase, proof round, lease and timestamps.
type journalRequest struct {
	TenantId                  string `gorm:"primaryKey"`
	Incarnation               uint   `gorm:"primaryKey;autoIncrement:false"`
	RequestID                 string `gorm:"primaryKey"`
	Epoch                     int64
	RequestHash               []byte
	PlacementGroup            int32
	PlacementEpoch            int64
	Revision                  int64
	ExpectedRevision          int64
	ExpectedEffectiveRevision int64
	ProofRound                int64
	Target                    control.Mode
	Actor, Reason, Phase      string
	CreatedAt, UpdatedAt      time.Time
	FinishedAt                *time.Time
	LeaseOwner                string `gorm:"default:null"`
	LeaseUntil                *time.Time
	LeaseGeneration           int64
}

func (journalRequest) TableName() string { return "iam_control_activation_requests" }

func (k journalKey) request(db *gorm.DB) *gorm.DB {
	return k.byID(db).Model(&journalRequest{})
}

func (k journalKey) byID(db *gorm.DB) *gorm.DB {
	return db.Where("tenant_id = ? AND incarnation = ? AND request_id = ?", k.tenant, k.incarnation, k.id)
}

// A savepoint rollback releases the fence lock but leaves the outer transaction's
// clear memo intact. Own the transaction and read a fresh snapshot after lock
// waits so the next writer sees the preceding writer's first receipt.
func (k journalKey) transaction(db *gorm.DB, fn func(*gorm.DB) error) error {
	if _, nested := db.Statement.ConnPool.(gorm.TxCommitter); nested {
		return errActivationFenced
	}
	var opts *sql.TxOptions
	if db.Dialector.Name() == "postgres" {
		opts = &sql.TxOptions{Isolation: sql.LevelReadCommitted}
	}
	return db.Transaction(func(tx *gorm.DB) error {
		id, err := lockControlTenant(tx, k.tenant)
		if err != nil {
			return err
		}
		if id != k.incarnation {
			return errActivationFenced
		}
		if err := rdb.ReadFenceIfEnforced(tx.Statement.Context, tx, k.tenant); err != nil {
			return err
		}
		return fn(tx)
	}, opts)
}

// Look up the original epoch before comparing the caller's expected
// revision, which may have been advanced by this very operation.
func replayJournalRequest(db *gorm.DB, key journalKey, hash []byte) (int64, error) {
	var epoch int64
	err := key.transaction(db, func(tx *gorm.DB) error {
		var err error
		epoch, err = key.replay(tx, hash)
		return err
	})
	if err != nil {
		return 0, err
	}
	return epoch, nil
}

// All three records share a request ID namespace under the tenant lock.
// Promotion retains the queue row, so prefer the epoch once it exists.
func (k journalKey) replay(tx *gorm.DB, hash []byte) (int64, error) {
	var row journalRequest
	err := k.request(tx).Select("epoch, request_hash").Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = k.byID(tx).Model(&shadowReceipt{}).Select("request_hash").Take(&row).Error
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = k.byID(tx).Model(&pendingReturn{}).Select("request_hash").Take(&row).Error
	}
	if err != nil {
		return 0, err
	}
	if len(hash) != sha256.Size || !bytes.Equal(row.RequestHash, hash) {
		return 0, errActivationFenced
	}
	return row.Epoch, nil
}

var errLeaseHeld = fmt.Errorf("%w: another pass holds the request", errActivationFenced)

// Generation zero acquires an unowned or expired lease. A renewal must
// present the live generation even if a pod has reacquired its own lease.
func claimJournalLease(db *gorm.DB, key journalKey, owner string, generation int64, ttl time.Duration) (int64, error) {
	if strings.TrimSpace(owner) == "" || generation < 0 || ttl < time.Microsecond {
		return 0, errActivationFenced
	}
	var next int64
	err := key.transaction(db, func(tx *gorm.DB) error {
		var row journalRequest
		err := key.request(tx).Select("lease_owner, lease_until, lease_generation").
			Where("finished_at IS NULL").Clauses(clause.Locking{Strength: "UPDATE"}).Take(&row).Error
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
		live := row.LeaseUntil != nil && row.LeaseUntil.After(now)
		next = row.LeaseGeneration
		if generation == 0 {
			if live {
				return errLeaseHeld
			}
			if next == math.MaxInt64 {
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
// The coordinator verifies both live replies and the persisted set.
func appendJournalReceipt(db *gorm.DB, worker string, generation int64, proof controljournal.ActivationReceipt) error {
	// Only decideAbort may insert ABORT, under the policy and placement locks.
	if generation <= 0 || worker == "" || !proof.ValidShape() || proof.Kind == controljournal.ReceiptAbort {
		return errActivationFenced
	}
	key := journalKey{proof.TenantId, proof.Incarnation, proof.RequestID}
	return key.transaction(db, func(tx *gorm.DB) error {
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
		var aborts int64
		if err := tx.Model(&journalReceipt{}).Where("tenant_id = ? AND incarnation = ? AND epoch = ? AND kind = ?", proof.TenantId, proof.Incarnation, proof.Epoch, controljournal.ReceiptAbort).Count(&aborts).Error; err != nil {
			return err
		}
		if (proof.Kind == controljournal.ReceiptAborted) != (aborts == 1) {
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
	})
}
