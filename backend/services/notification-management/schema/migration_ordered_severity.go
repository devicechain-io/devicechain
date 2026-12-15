// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270312120000",
	Migrate: func(tx *gorm.DB) error {
		// No backfill. An overlapping writer may already have changed
		// severity independently of severity_at.
		type notificationState struct {
			OrderedSeverity *string `gorm:"size:16"`
			SeverityCycle   *time.Time
		}
		m := tx.Migrator()
		for _, field := range []string{"OrderedSeverity", "SeverityCycle"} {
			if !m.HasColumn(&notificationState{}, field) {
				if err := m.AddColumn(&notificationState{}, field); err != nil {
					return err
				}
			}
		}
		return nil
	},
})
