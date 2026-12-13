// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270302000000",
	Migrate: func(tx *gorm.DB) error {
		// Old writers only set release_at. Leave their lease status unknown.
		type notificationDeferral struct {
			LeaseUntil *time.Time
		}
		snapshot := &notificationDeferral{}
		if tx.Migrator().HasColumn(snapshot, "LeaseUntil") {
			return nil
		}
		return tx.Migrator().AddColumn(snapshot, "LeaseUntil")
	},
})
