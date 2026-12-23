// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270420000201",
	Migrate: func(db *gorm.DB) error {
		// No existing serving build can create ota.assign operations. The
		// nullable column leaves pre-upgrade entries visible to audit readers.
		return db.Exec(`ALTER TABLE "device-management".audit_events ADD COLUMN IF NOT EXISTS read_authority text`).Error
	},
})
