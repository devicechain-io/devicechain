// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// IntentReconcileSchemaID is NewIntentReconcileSchema's frozen ID.
const IntentReconcileSchemaID = "20261130120000"

// The snapshots below are THIS migration's own shapes (migration 2, the reconciler's records).
// They are not the live model.IntentRuntime / model.IntentPlan types and must never be replaced by
// them (see migration_intents.go). There is no foreign key anywhere, and no row is seeded.

// intentRuntimeSnapshot is table intent_runtime: one row per intent, mutable bookkeeping of the
// reconciler. Nothing here is evidence; the evidence is the append-only intent_plans.
type intentRuntimeSnapshot struct {
	IntentId int64  `gorm:"primaryKey;autoIncrement:false;type:bigint"`
	TenantId string `gorm:"not null;size:128"`

	// NextDueAt is NULL while the intent is not (yet) scheduled: parked, or never evaluated.
	NextDueAt sql.NullTime
	// ClaimGen is bumped on every acquisition and is the fencing token.
	ClaimGen   int64  `gorm:"not null;default:0"`
	ClaimedBy  string `gorm:"not null;size:32;default:''"`
	ClaimUntil sql.NullTime

	BackoffStep int32 `gorm:"not null;default:0"`
	// DiscardStreak counts consecutive discarded evaluations ("five in a row" is OBSERVATION_UNSTABLE).
	DiscardStreak int32 `gorm:"not null;default:0"`
	// EffectiveIntervalSeconds is the duty-cycle stretch actually applied; 0 means as asked.
	EffectiveIntervalSeconds int32 `gorm:"not null;default:0"`

	LastInputsDigest string        `gorm:"not null;size:71;default:''"`
	LastPlanId       sql.NullInt64 `gorm:"type:bigint"`
	// LastMemberIds is the delta-varint encoding of the last completed walk's ascending device ids.
	LastMemberIds []byte

	UnchangedEvaluations int64 `gorm:"not null;default:0"`
	LastUnchangedAt      sql.NullTime

	Status     string `gorm:"not null;size:16;default:''"`
	StatusCode string `gorm:"not null;size:64;default:''"`
	// Health is '' | DEPENDENCY_UNAVAILABLE | OBSERVATION_UNSTABLE.
	Health string `gorm:"not null;size:32;default:''"`
	// OwnerQualifies is NULL when there is no answer.
	OwnerQualifies sql.NullBool
	OwnerCheckedAt sql.NullTime
	StatusAt       sql.NullTime
	ObservedAt     sql.NullTime

	// BulkChangeReady is NULL when readiness is unknown, never read as ready.
	BulkChangeReady          sql.NullBool
	BulkChangeReadyCheckedAt sql.NullTime
}

func (intentRuntimeSnapshot) TableName() string { return "intent_runtime" }

// intentPlanSnapshot is table intent_plans: APPEND-ONLY evidence, never updated.
type intentPlanSnapshot struct {
	ID       uint   `gorm:"primarykey"`
	TenantId string `gorm:"not null;size:128"`
	IntentId int64  `gorm:"not null;type:bigint"`
	Version  int32  `gorm:"not null"`
	Epoch    int64  `gorm:"not null"`
	// ClaimGen is the evaluation that produced the row.
	ClaimGen int64 `gorm:"not null"`
	// Mode's CHECK holds ACTIVE although no code writes it (see migration_intents.go).
	Mode        string    `gorm:"not null;size:8;check:chk_intent_plans_mode,mode IN ('SHADOW','ACTIVE')"`
	EvaluatedAt time.Time `gorm:"not null"`

	InputsDigest      string `gorm:"not null;size:71"`
	ObservationDigest string `gorm:"not null;size:71"`
	// The three bulk-change digests are '' when there is no drift.
	RequestDigest       string `gorm:"not null;size:71;default:''"`
	PlanDigest          string `gorm:"not null;size:71;default:''"`
	ContractDigest      string `gorm:"not null;size:71;default:''"`
	ApprovalKindAssumed string `gorm:"not null;size:16;default:''"`
	CompilerBuild       string `gorm:"not null;size:64"`

	TargetCount  int32 `gorm:"not null;default:0"`
	DriftCount   int32 `gorm:"not null;default:0"`
	PlannedLines int32 `gorm:"not null;default:0"`
	// Counts is canonical JSON by code.
	Counts string         `gorm:"not null;type:text"`
	Sample sql.NullString `gorm:"type:text"`
	// OperationRef is NULL in every build that cannot act.
	OperationRef sql.NullString `gorm:"size:160"`

	// TargetRejectedCode is device-management's refusal code for the target, '' when accepted.
	TargetRejectedCode string `gorm:"not null;size:64;default:''"`
	CeilingExceeded    bool   `gorm:"not null;default:false"`
	// JoinedCount, LeftCount and BacklogReconciles are NULL when unknown (no previous member set,
	// no walk), never 0.
	JoinedCount       sql.NullInt32
	LeftCount         sql.NullInt32
	BacklogReconciles sql.NullInt32
	BulkChangeReady   sql.NullBool
}

func (intentPlanSnapshot) TableName() string { return "intent_plans" }

// intentReconcileIndexes: the three indexes of the reconciler's tables.
//
//   - idx_intent_runtime_due: finds what is due;
//   - uix_intent_plans_claim: one evaluation, at most one plan row (retry dedup, and nothing else:
//     there is deliberately no uniqueness on the inputs digest, since the same inputs may recur);
//   - idx_intent_plans_intent: an intent's plans in order.
var intentReconcileIndexes = []intentIndex{
	{Table: "intent_runtime", Name: "idx_intent_runtime_due", Columns: []string{"next_due_at"}, Where: "next_due_at IS NOT NULL"},
	{Table: "intent_plans", Name: "uix_intent_plans_claim", Unique: true, Columns: []string{"intent_id", "claim_gen"}},
	{Table: "intent_plans", Name: "idx_intent_plans_intent", Columns: []string{"intent_id", "id"}},
}

// NewIntentReconcileSchema creates the reconciler's two tables (slice IL-5a). It is APPENDED after
// the intents migration and creates new tables only, so it touches nothing an earlier pod reads.
//
// Re-runnability: every table is AutoMigrate (a no-op when present) with its CHECK in the CREATE
// TABLE, every extra index is IF NOT EXISTS, nothing is seeded.
//
// A table added here gets no grant until RuntimeGrants (grants.go) names it.
func NewIntentReconcileSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: IntentReconcileSchemaID,
		Migrate: func(tx *gorm.DB) error {
			if err := tx.AutoMigrate(&intentRuntimeSnapshot{}, &intentPlanSnapshot{}); err != nil {
				return err
			}
			for _, ix := range intentReconcileIndexes {
				if err := createIntentIndex(tx, ix); err != nil {
					return fmt.Errorf("creating index %s: %w", ix.Name, err)
				}
			}
			return nil
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("the reconciler tables cannot be rolled back: dropping them would discard every recorded plan")
		},
	}
}
