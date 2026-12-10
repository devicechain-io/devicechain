// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270201120000",
	Migrate: func(db *gorm.DB) error {
		return db.Exec(usageDimensionsDDL).Error
	},
})

// usageDimensionsDDL is this migration's own snapshot of the imported daily usage
// dimensions, written as a literal. Nothing here reads the live tenantUsageDimension
// model, so that model can change without rewriting what a fresh install builds; a later
// change to the table is a new migration.
//
// One row per tenant, UTC day and dimension (registered_devices, commands_accepted),
// carrying the source's tenant incarnation (epoch) it was sealed under. Rows are written
// once and never updated. It carries tenant_id and is swept by the tenant purge through it.
// It is a plain table, kept after raw-event retention like tenant_usage_daily.
//
// Re-runnable (IF NOT EXISTS); the migration writes no rows.
const usageDimensionsDDL = `CREATE TABLE IF NOT EXISTS "event-management".tenant_usage_dimensions (
	tenant_id varchar(128) NOT NULL,
	day date NOT NULL,
	kind text NOT NULL CHECK (kind IN ('registered_devices', 'commands_accepted')),
	epoch timestamptz NOT NULL,
	count bigint NOT NULL CHECK (count >= 0),
	PRIMARY KEY (tenant_id, day, kind)
)`
