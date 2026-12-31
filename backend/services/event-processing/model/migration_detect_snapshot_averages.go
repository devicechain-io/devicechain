// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewDetectSnapshotAverages())

// Frozen migration snapshot: just the column this migration adds. Never replace it with the
// live DetectSnapshot model.
type detectSnapshotAveragesSchema struct {
	Averages []byte `gorm:"column:averages;type:bytea"`
}

func (detectSnapshotAveragesSchema) TableName() string { return "detect_snapshots" }

// NewDetectSnapshotAverages adds the column in which a checkpoint keeps the readings of the time
// window averages. Nullable, with no default: a replica older than it writes and reads the row
// without naming the column. The column check makes a replay a no-op.
func NewDetectSnapshotAverages() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270615000010",
		Migrate: func(tx *gorm.DB) error {
			if tx.Migrator().HasColumn(&detectSnapshotAveragesSchema{}, "averages") {
				return nil
			}
			return tx.Migrator().AddColumn(&detectSnapshotAveragesSchema{}, "Averages")
		},
		Rollback: func(tx *gorm.DB) error {
			if !tx.Migrator().HasColumn(&detectSnapshotAveragesSchema{}, "averages") {
				return nil
			}
			return tx.Migrator().DropColumn(&detectSnapshotAveragesSchema{}, "averages")
		},
	}
}
