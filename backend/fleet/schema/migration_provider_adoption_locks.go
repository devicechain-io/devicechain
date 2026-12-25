// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// PostgreSQL needs UPDATE on at least one user column for a row lock. Give the
// chart login a generated constant to lock on without making any grant or
// enrollment field writable. These literal column definitions are the snapshot.
var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270404000000",
	Migrate: func(tx *gorm.DB) error {
		if err := tx.Exec(`ALTER TABLE provider_project_grants ADD COLUMN IF NOT EXISTS
			adoption_lock boolean GENERATED ALWAYS AS (true) STORED`).Error; err != nil {
			return err
		}
		return tx.Exec(`ALTER TABLE provider_clusters ADD COLUMN IF NOT EXISTS
			adoption_lock boolean GENERATED ALWAYS AS (true) STORED`).Error
	},
})
