// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270313120000",
	Migrate: func(tx *gorm.DB) error {
		// No backfill. A row an older pod wrote is recognized by its missing clock, and
		// the flag defaults to false so that pod's inserts still succeed.
		type notificationState struct {
			SeverityUnverified bool `gorm:"not null;default:false"`
			SeverityCheckedAt  *time.Time
		}
		m := tx.Migrator()
		for _, field := range []string{"SeverityUnverified", "SeverityCheckedAt"} {
			if !m.HasColumn(&notificationState{}, field) {
				if err := m.AddColumn(&notificationState{}, field); err != nil {
					return err
				}
			}
		}
		return nil
	},
})
