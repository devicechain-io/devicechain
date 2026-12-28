// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// What the delivery process last saw, for the API process, which has no cluster credential: the
// cluster's executor enrollment, when delivery last ran for it, and each change's last report.
// Every column is nullable, so an older observer keeps writing its own.
var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270601000102",
	Migrate: func(tx *gorm.DB) error {
		for _, statement := range []string{
			`ALTER TABLE provider_clusters ADD COLUMN IF NOT EXISTS executor jsonb`,
			`ALTER TABLE provider_clusters ADD COLUMN IF NOT EXISTS delivery_at timestamptz`,
			`ALTER TABLE provider_instance_operation_deliveries ADD COLUMN IF NOT EXISTS phase text`,
			`ALTER TABLE provider_instance_operation_deliveries ADD COLUMN IF NOT EXISTS step text`,
			`ALTER TABLE provider_instance_operation_deliveries ADD COLUMN IF NOT EXISTS message text`,
			`ALTER TABLE provider_instance_operation_deliveries ADD COLUMN IF NOT EXISTS reported_at timestamptz`,
		} {
			if err := tx.Exec(statement).Error; err != nil {
				return err
			}
		}
		return nil
	},
})
