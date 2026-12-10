// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20261205120000",
	Migrate: func(tx *gorm.DB) error {
		type deviceState struct {
			InactivityAlarmTimeV2 *time.Time `gorm:"type:timestamptz"`
		}
		snapshot := &deviceState{}
		// Expand only. Older pods continue writing inactivity_alarm_time.
		if tx.Migrator().HasColumn(snapshot, "InactivityAlarmTimeV2") {
			return nil
		}
		return tx.Migrator().AddColumn(snapshot, "InactivityAlarmTimeV2")
	},
})
