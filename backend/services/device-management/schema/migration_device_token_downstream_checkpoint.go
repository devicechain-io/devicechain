// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewDeviceTokenDownstreamCheckpointSchema())

// Migration snapshot. The instance-wide checkpoint holds no tenant data.
type deviceTokenDownstreamCheckpoint struct {
	ID       int64  `gorm:"primaryKey;autoIncrement:false"`
	Revision int64  `gorm:"not null"`
	Payload  string `gorm:"type:text;not null"`
}

func NewDeviceTokenDownstreamCheckpointSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270122000000",
		Migrate: func(tx *gorm.DB) error {
			return tx.AutoMigrate(&deviceTokenDownstreamCheckpoint{})
		},
		Rollback: func(tx *gorm.DB) error {
			return dropTables(tx, []string{"device_token_downstream_checkpoints"})
		},
	}
}
