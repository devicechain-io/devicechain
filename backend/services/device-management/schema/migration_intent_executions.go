// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// intentExecutionPolicy and intentExecution are the shapes of an acting intent's permission as of
// this migration. They are not the live models and are never updated to match them.
type intentExecutionPolicy struct {
	TenantId  string    `gorm:"primaryKey;size:128;not null"`
	Enabled   bool      `gorm:"not null"`
	ChangedAt time.Time `gorm:"not null"`
	ChangedBy string    `gorm:"size:320;not null"`
}

func (intentExecutionPolicy) TableName() string { return "intent_execution_policies" }

type intentExecution struct {
	TenantId       string    `gorm:"primaryKey;size:128;not null"`
	IntentToken    string    `gorm:"primaryKey;size:128;not null"`
	IntentId       int64     `gorm:"not null"`
	Version        int32     `gorm:"not null"`
	Epoch          int64     `gorm:"not null"`
	CompilerBuild  string    `gorm:"size:64;not null"`
	Spec           string    `gorm:"type:text;not null"`
	SpecDigest     string    `gorm:"size:71;not null"`
	ApprovalDigest string    `gorm:"size:71;not null"`
	ApprovalRound  int32     `gorm:"not null"`
	Reviewed       string    `gorm:"type:text;not null"`
	TermsDigest    string    `gorm:"size:71;not null"`
	ExpiresAt      time.Time `gorm:"not null"`
	OfferedAt      time.Time `gorm:"not null"`

	State          string `gorm:"size:16;not null"`
	StopCode       string `gorm:"size:64;not null;default:''"`
	StartedBy      string `gorm:"size:320;not null;default:''"`
	StartedSession string `gorm:"size:128;not null;default:''"`
	StartedAt      *time.Time
	StoppedBy      string `gorm:"size:320;not null;default:''"`
	StoppedAt      *time.Time

	LastWaveAt    *time.Time
	LastWaveToken string `gorm:"size:128;not null;default:''"`
	LastCode      string `gorm:"size:64;not null;default:''"`
}

func (intentExecution) TableName() string { return "intent_executions" }

// Two new tables, empty until a tenant turns acting on. AutoMigrate of a table that exists already
// changes nothing, so a replay after a failure is safe.
var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270601080100",
	Migrate: func(db *gorm.DB) error {
		return db.AutoMigrate(&intentExecutionPolicy{}, &intentExecution{})
	},
})
