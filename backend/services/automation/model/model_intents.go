// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql"
	"time"

	"gorm.io/gorm"
)

// Intent is an intent's header: who owns it, where its lifecycle stands, its mutable draft and
// which version is published. It is audited. Field order mirrors the migration's snapshot
// chain, and TestIntentModelsMatchTheMigration holds the two in step.
//
// It has no ScopedBy(): an intent spans a group, most of it outside any one member's scope, so
// the scope callback refuses a scoped caller on every operation.
type Intent struct {
	ID        uint `gorm:"primarykey"`
	CreatedAt time.Time
	UpdatedAt time.Time
	DeletedAt gorm.DeletedAt `gorm:"index"`
	TenantId  string         `gorm:"not null;size:128"`

	Token       string         `gorm:"not null;size:128"`
	Name        string         `gorm:"not null;size:128"`
	Description sql.NullString `gorm:"size:1024"`
	Owner       string         `gorm:"not null;size:320"`

	Lifecycle   string `gorm:"not null;size:16;check:chk_intents_lifecycle,lifecycle IN ('DRAFT','SHADOW','ACTIVE','SUSPENDED','RETIRED')"`
	SuspendCode string `gorm:"not null;size:32;default:''"`
	Epoch       int64  `gorm:"not null;default:0"`

	DraftSpec        sql.NullString `gorm:"type:text"`
	DraftDigest      sql.NullString `gorm:"size:71"`
	PublishedVersion sql.NullInt32
	ShadowSince      sql.NullTime

	CreatedBy      sql.NullString `gorm:"size:320"`
	StateChangedBy sql.NullString `gorm:"size:320"`
	StateChangedAt sql.NullTime
}

// AuditLabel names the intent by its token in the audit journal.
func (i Intent) AuditLabel() string { return i.Token }

// DefaultOrder implements rdb.Sortable: newest first, token as the tiebreak.
func (Intent) DefaultOrder() string { return "intents.created_at DESC, intents.token ASC" }

// IntentVersion is one published version of an intent: frozen at publish and never changed. The
// runtime role may only insert and read it (schema.RuntimeGrants). It is audited.
type IntentVersion struct {
	ID        uint `gorm:"primarykey"`
	CreatedAt time.Time
	TenantId  string `gorm:"not null;size:128"`

	IntentId      int64  `gorm:"not null;type:bigint"`
	Version       int32  `gorm:"not null"`
	Spec          string `gorm:"not null;type:text"`
	SpecDigest    string `gorm:"not null;size:71"`
	SpecSchema    int32  `gorm:"not null"`
	CompilerBuild string `gorm:"not null;size:64"`

	GroupToken   string `gorm:"not null;size:255"`
	GroupVersion int32  `gorm:"not null"`
	PointKey     string `gorm:"not null;size:256"`
	Class        string `gorm:"not null;size:16"`

	PublishedBy string `gorm:"not null;size:320"`
}

// intentAuthorship keeps attribution off the two tables read whole by v1.18.
// Version zero is the mutable draft. Only DraftAuthors can be updated.
type intentAuthorship struct {
	TenantId     string         `gorm:"primaryKey;size:128;not null"`
	IntentId     int64          `gorm:"primaryKey;autoIncrement:false;not null"`
	Version      int32          `gorm:"primaryKey;autoIncrement:false;not null"`
	DraftAuthors sql.NullString `gorm:"type:text"`
	Authors      sql.NullString `gorm:"type:text"`
}

func (intentAuthorship) TableName() string { return "intent_authorship" }

// IntentEvent is one entry of an intent's append-only journal. It is AuditExempt: the journal is
// itself the record of the transition, written in the same transaction as the intent's own
// audited row.
type IntentEvent struct {
	ID             uint           `gorm:"primarykey"`
	TenantId       string         `gorm:"not null;size:128"`
	IntentId       int64          `gorm:"not null;type:bigint"`
	At             time.Time      `gorm:"not null"`
	Kind           string         `gorm:"not null;size:32"`
	Code           string         `gorm:"not null;size:64;default:''"`
	Actor          sql.NullString `gorm:"size:320"`
	Version        sql.NullInt32
	Epoch          sql.NullInt64
	ClaimGen       sql.NullInt64
	Note           sql.NullString `gorm:"size:1000"`
	NoteRedactedAt sql.NullTime
}

// AuditExempt implements rdb.AuditExempt.
func (IntentEvent) AuditExempt() bool { return true }

// IntentModels are the area's models, for tests that build their tables.
var IntentModels = []any{&Intent{}, &IntentVersion{}, &IntentEvent{}, &intentAuthorship{}}
