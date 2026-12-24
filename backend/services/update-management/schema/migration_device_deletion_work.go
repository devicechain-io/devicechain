// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270420000201",
	Migrate: func(tx *gorm.DB) error {
		type deviceDeletionWork struct {
			TenantId          string    `gorm:"primaryKey;size:128"`
			DeviceToken       string    `gorm:"primaryKey;size:128"`
			DeviceIncarnation uint64    `gorm:"primaryKey;autoIncrement:false"`
			DeletedAt         time.Time `gorm:"primaryKey"`
			AttemptedAt       time.Time `gorm:"not null;default:CURRENT_TIMESTAMP"`
			ClaimId           string    `gorm:"not null;size:64"`
		}
		if !tx.Migrator().HasTable(&deviceDeletionWork{}) {
			if err := tx.Migrator().CreateTable(&deviceDeletionWork{}); err != nil {
				return err
			}
		}
		return tx.Exec("CREATE INDEX IF NOT EXISTS ix_device_deletion_works_attempt ON device_deletion_works " +
			"(tenant_id, attempted_at, deleted_at, device_token, device_incarnation)").Error
	},
})
