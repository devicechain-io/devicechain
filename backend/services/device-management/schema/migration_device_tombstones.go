// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// deviceTombstone is the migration's own snapshot. The device ID is an
// incarnation identifier and has no foreign key to the deleted row.
type deviceTombstone struct {
	DeviceId    uint       `gorm:"primaryKey;autoIncrement:false"`
	TenantId    string     `gorm:"not null;size:128;index:idx_device_tombstones_capture,priority:1"`
	DeviceToken string     `gorm:"column:token;not null;size:128;index:idx_device_tombstones_capture,priority:2"`
	DeletedAt   time.Time  `gorm:"not null;index:idx_device_tombstones_capture,priority:3;index:idx_device_tombstones_unmarked,where:prune_after IS NULL"`
	PruneAfter  *time.Time `gorm:"index:idx_device_tombstones_prune,where:prune_after IS NOT NULL"`
}

func NewDeviceTombstonesSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID:       "20270111120000",
		Migrate:  func(tx *gorm.DB) error { return tx.AutoMigrate(&deviceTombstone{}) },
		Rollback: func(tx *gorm.DB) error { return dropTables(tx, []string{"device_tombstones"}) },
	}
}
