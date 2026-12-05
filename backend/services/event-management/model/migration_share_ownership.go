// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20261204091000",
	Migrate: func(tx *gorm.DB) error {
		// These nullable columns are metadata-only on the hypertable. Legacy
		// writers and rows leave them NULL, so the public reader excludes them.
		return tx.Exec(`ALTER TABLE "event-management".event_anchors
			ADD COLUMN IF NOT EXISTS share_device_id bigint,
			ADD COLUMN IF NOT EXISTS share_customer_id bigint`).Error
	},
})
