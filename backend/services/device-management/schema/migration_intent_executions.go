// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"database/sql"
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// These are the shapes of an acting intent's permission as of this migration. They are not the live
// models and are never updated to match them.
type intentExecutionPolicy struct {
	TenantId  string    `gorm:"primaryKey;size:128;not null"`
	Enabled   bool      `gorm:"not null"`
	ChangedAt time.Time `gorm:"not null"`
	ChangedBy string    `gorm:"size:320;not null"`
}

func (intentExecutionPolicy) TableName() string { return "intent_execution_policies" }

type intentOffer struct {
	TenantId       string    `gorm:"primaryKey;size:128;not null"`
	Token          string    `gorm:"primaryKey;size:128;not null"`
	IntentToken    string    `gorm:"size:128;not null"`
	IntentId       int64     `gorm:"not null"`
	Version        int32     `gorm:"not null"`
	Epoch          int64     `gorm:"not null"`
	CompilerBuild  string    `gorm:"size:64;not null"`
	Spec           string    `gorm:"type:text;not null"`
	SpecDigest     string    `gorm:"size:71;not null"`
	ApprovalDigest string    `gorm:"size:71;not null"`
	ApprovalRound  int32     `gorm:"not null"`
	Reviewers      string    `gorm:"type:text;not null"`
	TermsDigest    string    `gorm:"size:71;not null"`
	DeviceCount    int32     `gorm:"not null"`
	ExpiresAt      time.Time `gorm:"not null"`
	OfferedAt      time.Time `gorm:"not null"`
	Reviewed       string    `gorm:"type:text;not null"`
}

func (intentOffer) TableName() string { return "intent_offers" }

// An approval opens one permit, ever, and an intent has one open permit at a time.
type intentPermit struct {
	ID             uint      `gorm:"primarykey"`
	TenantId       string    `gorm:"size:128;not null;uniqueIndex:uix_intent_permits_approval,priority:1;uniqueIndex:uix_intent_permits_open,priority:1,where:closed_at IS NULL"`
	IntentToken    string    `gorm:"size:128;not null;uniqueIndex:uix_intent_permits_open,priority:2"`
	IntentId       int64     `gorm:"not null"`
	Version        int32     `gorm:"not null"`
	Epoch          int64     `gorm:"not null"`
	CompilerBuild  string    `gorm:"size:64;not null"`
	Spec           string    `gorm:"type:text;not null"`
	SpecDigest     string    `gorm:"size:71;not null"`
	ApprovalDigest string    `gorm:"size:71;not null;uniqueIndex:uix_intent_permits_approval,priority:2"`
	ApprovalRound  int32     `gorm:"not null"`
	Reviewers      string    `gorm:"type:text;not null"`
	TermsDigest    string    `gorm:"size:71;not null"`
	DeviceCount    int32     `gorm:"not null"`
	ExpiresAt      time.Time `gorm:"not null"`
	OfferedAt      time.Time `gorm:"not null"`
	DailyLimit     int64     `gorm:"not null"`
	StartedBy      string    `gorm:"size:320;not null"`
	StartedSession string    `gorm:"size:128;not null"`
	StartedAt      time.Time `gorm:"not null"`
	LeaseUntil     *time.Time
	LastWaveAt     *time.Time
	LastWaveToken  string `gorm:"size:128;not null;default:''"`
	LastCode       string `gorm:"size:64;not null;default:''"`
	ClosedAt       *time.Time
	StopCode       string `gorm:"size:64;not null;default:''"`
	ClosedBy       string `gorm:"size:320;not null;default:''"`
}

func (intentPermit) TableName() string { return "intent_permits" }

type intentPermitDevice struct {
	TenantId    string `gorm:"primaryKey;size:128;not null"`
	PermitId    int64  `gorm:"primaryKey;autoIncrement:false"`
	DeviceId    int64  `gorm:"primaryKey;autoIncrement:false"`
	Incarnation int64  `gorm:"not null"`
	Token       string `gorm:"size:128;not null"`
}

func (intentPermitDevice) TableName() string { return "intent_permit_devices" }

type intentPermitOperation struct{ IntentPermitId sql.NullInt64 }

func (intentPermitOperation) TableName() string { return "fleet_operations" }

type intentPermitLine struct{ IntentPermitId sql.NullInt64 }

func (intentPermitLine) TableName() string { return "fleet_operation_lines" }

// IntentExecutionsSchema adds four new tables, empty until a tenant turns acting on, and a nullable column on the bulk changes and
// their lines, which a previous release's inserts leave out. AutoMigrate adds only what is missing, so a
// replay after a failure is safe.
var IntentExecutionsSchema = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270601080100",
	Migrate: func(db *gorm.DB) error {
		return db.AutoMigrate(&intentExecutionPolicy{}, &intentOffer{}, &intentPermit{}, &intentPermitDevice{},
			&intentPermitOperation{}, &intentPermitLine{})
	},
})
