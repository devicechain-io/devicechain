// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"github.com/devicechain-io/dc-microservice/rdb"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270420000201",
	Migrate: func(db *gorm.DB) error {
		// No existing serving build can create ota.assign operations. The
		// nullable column leaves pre-upgrade entries visible to audit readers.
		return rdb.AlterBusyTable(db.Statement.Context, db, `"device-management".audit_events`, func(tx *gorm.DB) error {
			return tx.Exec(`ALTER TABLE "device-management".audit_events ADD COLUMN IF NOT EXISTS read_authority text`).Error
		})
	},
})
