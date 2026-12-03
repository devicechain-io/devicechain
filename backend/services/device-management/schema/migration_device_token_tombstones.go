// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// Migration snapshot. The composite key also lets tenant purge discover the
// owning tenant and erase its tombstones with the other tenant-owned rows.
type deviceTokenTombstone struct {
	TenantId            string    `gorm:"primaryKey;size:128;not null"`
	Token               string    `gorm:"primaryKey;size:128;not null"`
	DeletedAt           time.Time `gorm:"not null"`
	StrictMQTT          bool      `gorm:"not null"`
	BarrierSequence     *int64
	BarrierEpoch        *time.Time
	AwaitingSessionEnd  bool `gorm:"not null"`
	DrainedAt           *time.Time
	RecoveryFingerprint string `gorm:"size:64;not null"`
}

func NewDeviceTokenTombstonesSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270112160016",
		Migrate: func(tx *gorm.DB) error {
			if tx.Dialector.Name() == "postgres" {
				if err := tx.Exec(`ALTER TABLE "device-management".devices
					ADD COLUMN IF NOT EXISTS certificate_reset_at timestamptz`).Error; err != nil {
					return err
				}
			}
			return tx.AutoMigrate(&deviceTokenTombstone{})
		},
		Rollback: func(tx *gorm.DB) error {
			if tx.Dialector.Name() == "postgres" {
				if err := tx.Exec(`ALTER TABLE "device-management".devices
					DROP COLUMN IF EXISTS certificate_reset_at`).Error; err != nil {
					return err
				}
			}
			return dropTables(tx, []string{"device_token_tombstones"})
		},
	}
}
