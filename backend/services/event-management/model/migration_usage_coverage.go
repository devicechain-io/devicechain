// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// NewUsageCoverageSchema installs the empty usage-coverage evidence tables. The
// DDL is this migration's own snapshot, not the live structs, and every statement
// is IF NOT EXISTS, so a replay from the top converges.
//
// Every table carries a varchar tenant_id as the leading key, so the tenant-purge
// catalog of a pod of the previous release classifies it as a direct tenant table
// and sweeps it during a rolling upgrade. No pod of the previous release reads or
// writes these tables, and nothing in this release does outside tests. The
// migration creates no routines and needs only the area's usual privileges.
func NewUsageCoverageSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270214120000",
		Migrate: func(db *gorm.DB) error {
			for _, stmt := range usageCoverageDDL {
				if err := db.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		},
	}
}

var _ = MigrationChain.Register(NewUsageCoverageSchema())

var usageCoverageDDL = []string{
	`CREATE TABLE IF NOT EXISTS "event-management".tenant_usage_coverage_generations (
		tenant_id varchar(128) NOT NULL,
		epoch timestamptz NOT NULL,
		generation varchar(128) NOT NULL,
		first_hour timestamptz NOT NULL,
		sources text NOT NULL,
		PRIMARY KEY (tenant_id, epoch, generation)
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
