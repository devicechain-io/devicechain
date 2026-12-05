// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// TokenDownstreamDrain captures each stage's cut and checks it on any replica.
// A broker without this capability leaves quarantine governed by retention.
type TokenDownstreamDrain interface {
	DownstreamStages() int
	DownstreamCut(ctx context.Context, stage int) ([]TokenStreamCut, error)
	DownstreamDrained(ctx context.Context, stage int, cut []TokenStreamCut) (bool, error)
}

// ErrTokenDownstreamCutInvalidated means stream identity or topology changed.
// Unavailable or unsettled streams leave the fixed cut intact for the next pass.
var ErrTokenDownstreamCutInvalidated = errors.New("token reuse drain cut invalidated")

type TokenStreamCut struct {
	Stream       string    `json:"stream"`
	LastSequence uint64    `json:"lastSequence"`
	CreatedAt    time.Time `json:"createdAt"`
}

const (
	// Let in-flight admissions settle after the delete and MQTT drain before taking a cut.
	tokenDownstreamSettle = 30 * time.Second
	// Bound all optional downstream probes together.
	tokenDownstreamProbeBudget = time.Second
)

type tokenDownstreamProof struct {
	SettledThrough time.Time          `json:"settledThrough"`
	Cuts           [][]TokenStreamCut `json:"cuts"`
}

// The instance-wide cut contains only stream metadata. The revision prevents replicas
// from overwriting each other's progress while broker calls run outside DB transactions.
type deviceTokenDownstreamCheckpoint struct {
	ID       int64  `gorm:"primaryKey;autoIncrement:false"`
	Revision int64  `gorm:"not null"`
	Payload  string `gorm:"type:text;not null"`
}

func (deviceTokenDownstreamCheckpoint) AuditExempt() bool { return true }

const tokenDownstreamCheckpointID = 1

// Only the fenced early-release path provisions the checkpoint. Creating it at
// startup would make v1.12 user-management refuse every tenant purge.
func ensureTokenDownstreamCheckpoint(db *gorm.DB) error {
	if db.Migrator().HasTable(&deviceTokenDownstreamCheckpoint{}) {
		return nil
	}
	return db.Transaction(func(tx *gorm.DB) error {
		// Serialize first use across replicas. Postgres can race in the catalog
		// even with CREATE TABLE IF NOT EXISTS.
		if tx.Dialector.Name() == "postgres" {
			if err := tx.Exec(`SELECT pg_advisory_xact_lock(hashtextextended('device-management.device_token_downstream_checkpoints', 0))`).Error; err != nil {
				return err
			}
		}
		return tx.Exec(`CREATE TABLE IF NOT EXISTS device_token_downstream_checkpoints (
			id bigint PRIMARY KEY NOT NULL,
			revision bigint NOT NULL,
			payload text NOT NULL
		)`).Error
	})
}

func (checkpoint *deviceTokenDownstreamCheckpoint) save(db *gorm.DB, proof *tokenDownstreamProof) bool {
	payload, err := json.Marshal(proof)
	if err != nil {
		return false
	}
	revision := checkpoint.Revision + 1
	var result *gorm.DB
	if checkpoint.Revision == 0 {
		result = db.Clauses(clause.OnConflict{DoNothing: true}).Create(&deviceTokenDownstreamCheckpoint{
			ID: tokenDownstreamCheckpointID, Revision: revision, Payload: string(payload),
		})
	} else {
		result = db.Model(&deviceTokenDownstreamCheckpoint{}).
			Where("id = ? AND revision = ?", tokenDownstreamCheckpointID, checkpoint.Revision).
			Updates(map[string]any{"revision": revision, "payload": string(payload)})
	}
	if result.Error != nil || result.RowsAffected != 1 {
		return false
	}
	checkpoint.Revision = revision
	return true
}

func (api *Api) tokenQuarantineRolloutFenceRaised() bool {
	if api.tokenQuarantineFenceForTest {
		return true
	}
	// TODO: Read the shared rollout fence.
	return false
}

// probeDownstreamDrain advances one stream-wide proof for all tombstones settled before its
// first cut. Only the prune pass calls it, outside the per-token transactions.
func (api *Api) probeDownstreamDrain(ctx context.Context, settledAt time.Time) *tokenDownstreamProof {
	drain, ok := api.TokenQuarantine.(TokenDownstreamDrain)
	if !ok {
		return nil
	}
	stages := drain.DownstreamStages()
	if stages <= 0 {
		return nil
	}
	budget := tokenDownstreamProbeBudget
	if deadline, ok := ctx.Deadline(); ok {
		// Reserve most of the remaining pass even when its caller set a shorter deadline.
		budget = min(budget, time.Until(deadline)/4)
	}
	probeCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	db := api.RDB.DB(core.WithSystemContext(probeCtx))
	if err := ensureTokenDownstreamCheckpoint(db); err != nil {
		return nil
	}
	var checkpoint deviceTokenDownstreamCheckpoint
	err := db.Take(&checkpoint, tokenDownstreamCheckpointID).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	var proof *tokenDownstreamProof
	if checkpoint.Revision != 0 {
		if err := json.Unmarshal([]byte(checkpoint.Payload), &proof); err != nil {
			return nil
		}
	}
	if proof != nil && (proof.SettledThrough.IsZero() || len(proof.Cuts) == 0 || len(proof.Cuts) > stages) {
		checkpoint.save(db, nil)
		return nil
	}
	if proof != nil && proof.SettledThrough.Before(settledAt) {
		// Rebase only when no tombstone on any page can still use the old cut.
		// Match draining() and the max(deleted_at, drained_at) reuse deadline.
		cutoff := proof.SettledThrough.Add(-tokenDownstreamSettle)
		var covered DeviceTokenTombstone
		err := db.Select("token").Where("deleted_at <= ? AND NOT awaiting_session_end", cutoff).
			Where("(drained_at <= ? OR (drained_at IS NULL AND NOT strict_mqtt))", cutoff).
			Take(&covered).Error
		switch {
		case errors.Is(err, gorm.ErrRecordNotFound):
			proof = nil
		case err != nil:
			return nil
		}
	}
	if proof == nil {
		proof = &tokenDownstreamProof{SettledThrough: api.deletionNow()}
	}
	// Recheck earlier cuts on every pass. An epoch change discards downstream cuts too, since
	// their boundaries relied on the earlier stage having drained.
	for stage := range stages {
		if probeCtx.Err() != nil {
			return nil
		}
		if len(proof.Cuts) == stage {
			cut, err := drain.DownstreamCut(probeCtx, stage)
			if err != nil || len(cut) == 0 {
				return nil
			}
			proof.Cuts = append(proof.Cuts, cut)
			if !checkpoint.save(db, proof) {
				return nil
			}
		}
		drained, err := drain.DownstreamDrained(probeCtx, stage, proof.Cuts[stage])
		if err != nil {
			if errors.Is(err, ErrTokenDownstreamCutInvalidated) {
				checkpoint.save(db, nil)
			}
			return nil
		}
		if !drained {
			return nil
		}
	}
	if probeCtx.Err() != nil {
		return nil
	}
	return proof
}

func recordTokenEarlyRelease(tx *gorm.DB, row DeviceTokenTombstone, proof *tokenDownstreamProof) error {
	evidence := struct {
		Generation     int64              `json:"generation"`
		SettledThrough time.Time          `json:"settledThrough"`
		StageCuts      [][]TokenStreamCut `json:"stageCuts"`
	}{Generation: row.Generation, SettledThrough: proof.SettledThrough, StageCuts: proof.Cuts}
	detail, err := json.Marshal(evidence)
	if err != nil {
		return err
	}
	return tx.Create(&rdb.AuditEvent{
		TenantId: row.TenantId, OccurredTime: time.Now().UTC(), Category: rdb.AuditCategoryAuth,
		Actor: "system", Operation: "device.token-quarantine-early-release", EntityLabel: row.Token + " " + string(detail),
	}).Error
}
