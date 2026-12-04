// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql"
	"time"
)

// IntentRuntime is one intent's reconciler bookkeeping: when it is next due, who holds its claim,
// and what the last evaluation concluded. It is MUTABLE and is not evidence; the evidence is the
// append-only IntentPlan. It is AuditExempt: a row rewritten every few seconds per intent would
// drown the audit journal, and the journal of what changed is intent_events.
//
// Field order mirrors the migrations. TestReconcileModelsMatchTheMigration holds it in step.
type IntentRuntime struct {
	IntentId int64  `gorm:"primaryKey;autoIncrement:false;type:bigint"`
	TenantId string `gorm:"not null;size:128"`

	NextDueAt  sql.NullTime
	ClaimGen   int64  `gorm:"not null;default:0"`
	ClaimedBy  string `gorm:"not null;size:32;default:''"`
	ClaimUntil sql.NullTime

	BackoffStep              int32 `gorm:"not null;default:0"`
	DiscardStreak            int32 `gorm:"not null;default:0"`
	EffectiveIntervalSeconds int32 `gorm:"not null;default:0"`

	LastInputsDigest string        `gorm:"not null;size:71;default:''"`
	LastPlanId       sql.NullInt64 `gorm:"type:bigint"`
	LastMemberIds    []byte

	UnchangedEvaluations int64 `gorm:"not null;default:0"`
	LastUnchangedAt      sql.NullTime

	Status         string `gorm:"not null;size:16;default:''"`
	StatusCode     string `gorm:"not null;size:64;default:''"`
	Health         string `gorm:"not null;size:32;default:''"`
	OwnerQualifies sql.NullBool
	OwnerCheckedAt sql.NullTime
	StatusAt       sql.NullTime
	ObservedAt     sql.NullTime

	BulkChangeReady          sql.NullBool
	BulkChangeReadyCheckedAt sql.NullTime

	// StatusEpoch is the intent epoch Status, StatusCode and Health were computed in, written by
	// the same completion that writes them. NULL means the epoch is not recorded (a pod of an
	// earlier build wrote the status), which a reader takes as unknown, never as current. It is
	// last because a later migration added it (schema.NewIntentStatusEpochSchema).
	StatusEpoch sql.NullInt64 `gorm:"type:bigint"`
	// ClaimEpoch identifies the epoch that owns the current lease and due schedule.
	ClaimEpoch sql.NullInt64 `gorm:"type:bigint"`
}

// AuditExempt implements rdb.AuditExempt.
func (IntentRuntime) AuditExempt() bool { return true }

// IntentPlan is one recorded plan: evidence of what an evaluation observed and what the bulk
// change it would create looks like. It is APPEND-ONLY by privilege (the runtime role has no UPDATE
// on it) and AuditExempt: it is itself the record.
type IntentPlan struct {
	ID       uint   `gorm:"primarykey"`
	TenantId string `gorm:"not null;size:128"`
	IntentId int64  `gorm:"not null;type:bigint"`
	Version  int32  `gorm:"not null"`
	Epoch    int64  `gorm:"not null"`
	ClaimGen int64  `gorm:"not null"`

	Mode        string    `gorm:"not null;size:8;check:chk_intent_plans_mode,mode IN ('SHADOW','ACTIVE')"`
	EvaluatedAt time.Time `gorm:"not null"`

	InputsDigest        string `gorm:"not null;size:71"`
	ObservationDigest   string `gorm:"not null;size:71"`
	RequestDigest       string `gorm:"not null;size:71;default:''"`
	PlanDigest          string `gorm:"not null;size:71;default:''"`
	ContractDigest      string `gorm:"not null;size:71;default:''"`
	ApprovalKindAssumed string `gorm:"not null;size:16;default:''"`
	CompilerBuild       string `gorm:"not null;size:64"`

	TargetCount  int32          `gorm:"not null;default:0"`
	DriftCount   int32          `gorm:"not null;default:0"`
	PlannedLines int32          `gorm:"not null;default:0"`
	Counts       string         `gorm:"not null;type:text"`
	Sample       sql.NullString `gorm:"type:text"`
	OperationRef sql.NullString `gorm:"size:160"`

	TargetRejectedCode string `gorm:"not null;size:64;default:''"`
	CeilingExceeded    bool   `gorm:"not null;default:false"`
	JoinedCount        sql.NullInt32
	LeftCount          sql.NullInt32
	BacklogReconciles  sql.NullInt32
	BulkChangeReady    sql.NullBool
	BulkChangeEligible sql.NullBool
}

// Evaluation events have their own retention and share the intent's tenant scope.
type evaluationEvent struct {
	ID       uint
	TenantId string
	IntentId int64
	At       time.Time
	Kind     string
	Code     string
	Epoch    int64
	ClaimGen int64
	Version  int32
}

func (evaluationEvent) TableName() string { return "intent_evaluation_events" }
func (evaluationEvent) AuditExempt() bool { return true }

type pruneQueueEntry struct {
	IntentId    int64
	TenantId    string
	DueAt       sql.NullTime
	JournalFrom sql.NullTime
}

func (pruneQueueEntry) TableName() string { return "intent_prune_queue" }

// AuditExempt implements rdb.AuditExempt.
func (IntentPlan) AuditExempt() bool { return true }

// ReconcileModels are the reconciler's models, for tests that build their tables.
var ReconcileModels = []any{&IntentRuntime{}, &IntentPlan{}}

// TableName pins the name: gorm's plural of "runtime" is not the migration's table.
func (IntentRuntime) TableName() string { return "intent_runtime" }

// TableName is the migration's table name.
func (IntentPlan) TableName() string { return "intent_plans" }
