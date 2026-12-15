// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

type usageCoverage20270312 struct {
	DrainedThrough *time.Time `gorm:"type:date"`
}

func (usageCoverage20270312) TableName() string { return "usage_command_coverage" }

var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270312120000",
	Migrate: func(db *gorm.DB) error {
		if err := withUsageLockBudget(func(tx *gorm.DB) error {
			snapshot := &usageCoverage20270312{}
			if tx.Migrator().HasColumn(snapshot, "DrainedThrough") {
				return nil
			}
			return tx.Migrator().AddColumn(snapshot, "DrainedThrough")
		})(db); err != nil {
			return err
		}

		// Find the oldest batch without scanning all writers. Build outside
		// the transaction so old pods can keep admitting commands. A failed
		// concurrent build can leave an invalid index that IF NOT EXISTS skips.
		var invalid bool
		if err := db.Raw(`SELECT EXISTS (SELECT 1 FROM pg_index
			WHERE indexrelid = to_regclass('"command-delivery".idx_usage_command_stripes_day')
			AND NOT indisvalid)`).Scan(&invalid).Error; err != nil {
			return err
		}
		if invalid {
			if err := db.Exec(`DROP INDEX CONCURRENTLY IF EXISTS "command-delivery".idx_usage_command_stripes_day`).Error; err != nil {
				return err
			}
		}
		return db.Exec(`CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_usage_command_stripes_day
			ON "command-delivery".tenant_usage_command_stripes (day)`).Error
	},
})
