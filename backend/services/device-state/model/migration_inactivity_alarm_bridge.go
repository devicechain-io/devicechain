// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20261205120000",
	Migrate: func(tx *gorm.DB) error {
		// Expand only. Older pods continue writing inactivity_alarm_time.
		return tx.Exec(`ALTER TABLE "device-state".device_states
			ADD COLUMN IF NOT EXISTS inactivity_alarm_time_v2 timestamptz`).Error
	},
})
