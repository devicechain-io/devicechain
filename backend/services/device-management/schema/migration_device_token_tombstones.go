// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewDeviceTokenTombstonesSchema())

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
		ID: "20270115000016",
		Migrate: func(tx *gorm.DB) error {
			return tx.AutoMigrate(&deviceTokenTombstone{})
		},
		Rollback: func(tx *gorm.DB) error {
			return dropTables(tx, []string{"device_token_tombstones"})
		},
	}
}
