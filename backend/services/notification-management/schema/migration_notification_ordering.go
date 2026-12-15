// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270311120000",
	Migrate: func(tx *gorm.DB) error {
		// Nullable for overlapping writers. Neither a severity event time
		// nor an unleased hold can be reconstructed from delivery times.
		type notificationState struct {
			SeverityAt *time.Time
		}
		type notificationDeferral struct {
			HoldUntil *time.Time
		}
		m := tx.Migrator()
		if !m.HasColumn(&notificationState{}, "SeverityAt") {
			if err := m.AddColumn(&notificationState{}, "SeverityAt"); err != nil {
				return err
			}
		}
		if !m.HasColumn(&notificationDeferral{}, "HoldUntil") {
			return m.AddColumn(&notificationDeferral{}, "HoldUntil")
		}
		return nil
	},
})
