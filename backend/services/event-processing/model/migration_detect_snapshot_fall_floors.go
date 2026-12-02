// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// Frozen migration snapshot: just the column this migration adds. Never replace it with the
// live DetectSnapshot model.
type detectSnapshotFallFloorsSchema struct {
	FallFloors []byte `gorm:"column:fall_floors;type:bytea"`
}

func (detectSnapshotFallFloorsSchema) TableName() string { return "detect_snapshots" }

// NewDetectSnapshotFallFloors adds the column in which a checkpoint keeps its own copy of the
// engine's last-clear instants. Nullable, with no default: a replica older than it inserts and
// updates the checkpoint row without naming the column, and reads the row without it. The
// column check makes a replay a no-op.
func NewDetectSnapshotFallFloors() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20261201000000",
		Migrate: func(tx *gorm.DB) error {
			if tx.Migrator().HasColumn(&detectSnapshotFallFloorsSchema{}, "fall_floors") {
				return nil
			}
			return tx.Migrator().AddColumn(&detectSnapshotFallFloorsSchema{}, "FallFloors")
		},
		Rollback: func(tx *gorm.DB) error {
			if !tx.Migrator().HasColumn(&detectSnapshotFallFloorsSchema{}, "fall_floors") {
				return nil
			}
			return tx.Migrator().DropColumn(&detectSnapshotFallFloorsSchema{}, "fall_floors")
		},
	}
}
