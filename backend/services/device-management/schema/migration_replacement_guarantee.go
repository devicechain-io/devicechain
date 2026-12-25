// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"github.com/devicechain-io/dc-microservice/rdb"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// What was known about the outgoing unit's work, and what a person accepted. Earlier rows, and rows
// an older pod writes, stay NULL: not recorded.
var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270420000307",
	Migrate: func(db *gorm.DB) error {
		return rdb.AlterBusyTable(db.Statement.Context, db, `"device-management".device_replacements`, func(tx *gorm.DB) error {
			return tx.Exec(`ALTER TABLE "device-management".device_replacements
				ADD COLUMN IF NOT EXISTS guarantee varchar(32),
				ADD COLUMN IF NOT EXISTS confirmation_reason varchar(1024),
				ADD COLUMN IF NOT EXISTS open_updates jsonb,
				ADD COLUMN IF NOT EXISTS covered_routes jsonb`).Error
		})
	},
})
