// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// A delivery belongs to one immutable dispatch. Replay after table creation
// must still install the reference without disturbing in-flight attempts.
var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270219004200",
	Migrate: func(tx *gorm.DB) error {
		type providerInstanceOperationDelivery struct {
			OperationID    string     `gorm:"type:text;primaryKey"`
			DispatchDigest string     `gorm:"type:text;not null"`
			Revision       int64      `gorm:"not null"`
			Attempted      bool       `gorm:"not null"`
			ObservedUID    string     `gorm:"type:text;not null"`
			Failures       int64      `gorm:"not null"`
			RetryAt        *time.Time `gorm:"type:timestamptz"`
			Quarantine     string     `gorm:"type:text;not null"`
		}
		snapshot := &providerInstanceOperationDelivery{}
		if !tx.Migrator().HasTable(snapshot) {
			if err := tx.Migrator().CreateTable(snapshot); err != nil {
				return err
			}
		}
		exists, err := constraintExists(tx, "provider_instance_operation_deliveries", "fk_provider_instance_operation_deliveries_dispatch")
		if err != nil || exists {
			return err
		}
		return tx.Exec(`ALTER TABLE provider_instance_operation_deliveries
			ADD CONSTRAINT fk_provider_instance_operation_deliveries_dispatch
			FOREIGN KEY (operation_id) REFERENCES provider_instance_operation_dispatches (operation_id)`).Error
	},
})
