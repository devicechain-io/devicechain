// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// This snapshot installs empty evidence tables. Every table carries tenant_id as
// the leading key, so the existing tenant-purge catalog can classify and sweep it.
// The migration creates no capture rules and needs only the area's usual privileges.
var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20261211120000",
	Migrate: func(db *gorm.DB) error {
		for _, stmt := range usageCoverageDDL {
			if err := db.Exec(stmt).Error; err != nil {
				return err
			}
		}
		return nil
	},
})

var usageCoverageDDL = []string{
	`CREATE TABLE IF NOT EXISTS "event-management".tenant_usage_coverage_generations (
		tenant_id varchar(128) PRIMARY KEY,
		epoch timestamptz NOT NULL,
		generation varchar(128) NOT NULL,
		first_hour timestamptz NOT NULL,
		sources text NOT NULL
	)`,
	`CREATE TABLE IF NOT EXISTS "event-management".tenant_usage_coverage_receipts (
		tenant_id varchar(128) NOT NULL,
		epoch timestamptz NOT NULL,
		generation varchar(128) NOT NULL,
		source varchar(128) NOT NULL,
		receipt varchar(256) COLLATE "C" NOT NULL,
		hour timestamptz NOT NULL,
		outcome varchar(16),
		device_token varchar(128),
		PRIMARY KEY (tenant_id, epoch, generation, source, receipt)
	)`,
	`CREATE INDEX IF NOT EXISTS idx_usage_coverage_receipts_hour
		ON "event-management".tenant_usage_coverage_receipts (tenant_id, epoch, generation, hour, source, receipt)`,
	`CREATE TABLE IF NOT EXISTS "event-management".tenant_usage_coverage_hours (
		tenant_id varchar(128) NOT NULL,
		epoch timestamptz NOT NULL,
		generation varchar(128) NOT NULL,
		hour timestamptz NOT NULL,
		sources text NOT NULL,
		PRIMARY KEY (tenant_id, epoch, generation, hour)
	)`,
}
