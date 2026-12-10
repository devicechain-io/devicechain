// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270201120000",
	Migrate: func(db *gorm.DB) error {
		for _, ddl := range usageInventoryDDL {
			if err := db.Exec(ddl).Error; err != nil {
				return err
			}
		}
		return nil
	},
})

// usageInventoryDDL is this migration's own snapshot of the registered-device meter,
// written as literals. Nothing here reads a live model, so the live sealer and reader
// (internal/usageinventory) can change without rewriting what a fresh install builds; a
// later change to these tables is a new migration.
//
//   - usage_inventory_seals holds one row per UTC day whose day-end registry balance was
//     taken under the device write fence. It names no tenant, so the tenant purge lists
//     it as exempt, one release ahead of this migration.
//   - tenant_usage_inventory holds each tenant's balance at a sealed cutoff, and is swept
//     by the tenant purge through its tenant_id column. A sealed day with no row for a
//     tenant is a measured zero.
//
// Both statements are re-runnable (IF NOT EXISTS); the migration writes no rows.
var usageInventoryDDL = []string{
	`CREATE TABLE IF NOT EXISTS "device-management".usage_inventory_seals (
		day date PRIMARY KEY
	)`,
	`CREATE TABLE IF NOT EXISTS "device-management".tenant_usage_inventory (
		tenant_id varchar(128) NOT NULL,
		day date NOT NULL,
		count bigint NOT NULL CHECK (count >= 0),
		PRIMARY KEY (tenant_id, day)
	)`,
}
