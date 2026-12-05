// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"database/sql"
	"errors"
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

const ConfigurationCountsSchemaID = "20261205210000"

var _ = MigrationChain.Register(NewConfigurationCountsSchema())

// configurationCountsSnapshot is the frozen additive migration shape. The text tenant
// column also lets the v1.12 catalog-driven purge sweep this table during a rolling upgrade.
type configurationCountsSnapshot struct {
	TenantId        string    `gorm:"primaryKey;size:128;not null"`
	IntentId        int64     `gorm:"primaryKey;autoIncrement:false;type:bigint;not null"`
	RequestedAt     time.Time `gorm:"not null"`
	NextEligibleAt  time.Time `gorm:"not null"`
	LeaseUntil      sql.NullTime
	LeaseGeneration int64          `gorm:"type:bigint;not null;default:0"`
	Epoch           int64          `gorm:"type:bigint;not null"`
	Version         int32          `gorm:"not null"`
	Snapshot        sql.NullString `gorm:"type:text"`
	Reason          string         `gorm:"size:64;not null;default:''"`
}

func (configurationCountsSnapshot) TableName() string { return "intent_configuration_counts" }

func NewConfigurationCountsSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: ConfigurationCountsSchemaID,
		Migrate: func(db *gorm.DB) error {
			if !db.Migrator().HasTable(&configurationCountsSnapshot{}) {
				if err := db.Migrator().CreateTable(&configurationCountsSnapshot{}); err != nil {
					return err
				}
			}
			return db.Exec(`CREATE INDEX IF NOT EXISTS idx_intent_configuration_counts_due
				ON intent_configuration_counts (next_eligible_at, tenant_id, intent_id)`).Error
		},
		Rollback: func(*gorm.DB) error { return errors.New("configuration count storage cannot be rolled back") },
	}
}
