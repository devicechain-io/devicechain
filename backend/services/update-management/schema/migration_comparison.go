// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

type rolloutComparison struct {
	TenantId        string    `gorm:"size:128;primaryKey"`
	RolloutId       uint      `gorm:"primaryKey;autoIncrement:false"`
	ArtifactId      uint      `gorm:"not null"`
	TenantEpoch     int64     `gorm:"not null"`
	State           string    `gorm:"size:16;not null"`
	DecisionVersion int       `gorm:"not null"`
	EvidenceDigest  string    `gorm:"size:71;not null"`
	Frozen          string    `gorm:"type:text;not null"`
	PlannedAt       time.Time `gorm:"not null"`
	StartedAt       *time.Time
	DecidedAt       *time.Time
}

type comparisonMember struct {
	TenantId    string `gorm:"size:128;primaryKey"`
	RolloutId   uint   `gorm:"primaryKey;autoIncrement:false"`
	DeviceToken string `gorm:"size:128;primaryKey"`
	TenantEpoch int64  `gorm:"not null"`
	DeviceID    uint64 `gorm:"not null"`
	Incarnation uint64 `gorm:"not null"`
	Generation  *uint64
	PairIndex   int `gorm:"not null"`
	Cohort      int `gorm:"not null"`
}

// The new tables and their cascades commit together. Only the FK parents
// have live writers during the upgrade.
var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270715000201",
	Migrate: func(db *gorm.DB) error {
		create := func(tx *gorm.DB) error {
			if tx.Migrator().HasTable(&rolloutComparison{}) {
				return nil
			}
			if err := tx.Migrator().CreateTable(&rolloutComparison{}, &comparisonMember{}); err != nil {
				return err
			}
			if tx.Dialector.Name() != "postgres" {
				return nil
			}
			if err := tx.Exec(`ALTER TABLE rollout_comparisons
				ADD FOREIGN KEY (rollout_id) REFERENCES update_rollouts(id) ON DELETE CASCADE,
				ADD FOREIGN KEY (artifact_id) REFERENCES artifacts(id) ON DELETE CASCADE`).Error; err != nil {
				return err
			}
			return tx.Exec(`ALTER TABLE comparison_members ADD FOREIGN KEY (tenant_id, rollout_id)
				REFERENCES rollout_comparisons(tenant_id, rollout_id) ON DELETE CASCADE`).Error
		}
		if db.Dialector.Name() != "postgres" {
			return db.Transaction(create)
		}
		return rdb.AlterBusyTables(db.Statement.Context, db, rdb.ShareRowExclusive,
			[]string{`"update-management".update_rollouts`, `"update-management".artifacts`}, create)
	},
})
