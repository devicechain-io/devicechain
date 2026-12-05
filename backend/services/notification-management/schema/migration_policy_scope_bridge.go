// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20261205120000",
	Migrate: func(tx *gorm.DB) error {
		// Nullable to preserve the distinction between NULL and a blank token.
		return tx.Exec(`ALTER TABLE "notification-management".notification_policies
			ADD COLUMN IF NOT EXISTS device_type_token_v2 varchar(128)`).Error
	},
})
