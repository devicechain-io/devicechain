// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"errors"
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

const OutcomesSchemaID = "20270615000003"

var _ = MigrationChain.Register(NewOutcomesSchema())

type outcomeRuntimeSnapshot struct {
	TenantId   string    `gorm:"primaryKey;size:128;not null"`
	ClaimGen   int64     `gorm:"not null"`
	ClaimUntil time.Time `gorm:"not null"`
	DueAt      time.Time `gorm:"not null"`
	State      string    `gorm:"type:text;not null"`
}

func (outcomeRuntimeSnapshot) TableName() string { return "outcome_runtime" }

type outcomeVersionSnapshot struct {
	TenantId      string    `gorm:"primaryKey;size:128;not null"`
	Token         string    `gorm:"primaryKey;size:128;not null"`
	Version       int32     `gorm:"primaryKey;autoIncrement:false;not null"`
	Spec          string    `gorm:"type:text;not null"`
	SpecDigest    string    `gorm:"size:71;not null"`
	CompilerBuild string    `gorm:"size:64;not null"`
	PublishedBy   string    `gorm:"size:320;not null"`
	PublishedAt   time.Time `gorm:"not null"`
}

func (outcomeVersionSnapshot) TableName() string { return "outcome_versions" }

type outcomeDecisionSnapshot struct {
	TenantId    string    `gorm:"primaryKey;size:128;not null"`
	Digest      string    `gorm:"primaryKey;size:71;not null"`
	Token       string    `gorm:"size:128;not null"`
	Version     int32     `gorm:"not null"`
	EvaluatedAt time.Time `gorm:"not null"`
	Evidence    string    `gorm:"type:text;not null"`
	Action      string    `gorm:"size:16;not null"`
	Next        *int64
	Reason      string `gorm:"size:64;not null"`
}

func (outcomeDecisionSnapshot) TableName() string { return "outcome_decisions" }

type outcomeApprovalSnapshot struct {
	TenantId       string `gorm:"primaryKey;size:128;not null"`
	Digest         string `gorm:"primaryKey;size:71;not null"`
	DecisionDigest string `gorm:"size:71;not null"`
	Evidence       string `gorm:"type:text;not null"`
	Reviews        string `gorm:"type:text;not null"`
	RevokedAt      *time.Time
	RevokedBy      *string `gorm:"size:320"`
}

func (outcomeApprovalSnapshot) TableName() string { return "outcome_approvals" }

// NewOutcomesSchema leaves the v1 publication and evaluation shapes alone.
// Every key starts with the directly purgeable tenant token. No foreign key
// constrains the order in which older pods erase the tables.
func NewOutcomesSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: OutcomesSchemaID,
		Migrate: func(db *gorm.DB) error {
			for _, row := range []any{&outcomeRuntimeSnapshot{}, &outcomeVersionSnapshot{}, &outcomeDecisionSnapshot{}, &outcomeApprovalSnapshot{}} {
				if !db.Migrator().HasTable(row) {
					if err := db.Migrator().CreateTable(row); err != nil {
						return err
					}
				}
			}
			for _, ddl := range []string{
				`CREATE INDEX IF NOT EXISTS idx_outcome_retention ON outcome_decisions (tenant_id, evaluated_at, digest)`,
				`CREATE INDEX IF NOT EXISTS idx_outcome_pins ON outcome_approvals (tenant_id, decision_digest) WHERE revoked_at IS NULL`,
			} {
				if err := db.Exec(ddl).Error; err != nil {
					return err
				}
			}
			return nil
		},
		Rollback: func(*gorm.DB) error { return errors.New("outcome storage cannot be rolled back") },
	}
}
