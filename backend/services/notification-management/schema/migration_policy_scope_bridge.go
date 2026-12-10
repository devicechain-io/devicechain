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
		// A migration-local snapshot of just the column this adds, never the live model.
		// Expand only: older pods continue writing device_type_token. Nullable, with no
		// default, to preserve the distinction between NULL and a blank token and so an
		// older pod's insert, which omits the column, still succeeds.
		type notificationPolicy struct {
			DeviceTypeTokenV2 *string `gorm:"type:varchar(128)"`
		}
		snapshot := &notificationPolicy{}
		if tx.Migrator().HasColumn(snapshot, "DeviceTypeTokenV2") {
			return nil
		}
		return tx.Migrator().AddColumn(snapshot, "DeviceTypeTokenV2")
	},
})
