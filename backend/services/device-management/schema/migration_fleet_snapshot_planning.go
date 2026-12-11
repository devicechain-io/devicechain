// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"database/sql"
	"errors"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewFleetSnapshotPlanningSchema())

type fleetSnapshotPlanningHeader struct {
	SnapshotId     sql.NullInt64
	PlanningCursor sql.NullInt32
	PlanningCopied sql.NullInt32
	PlanningDigest sql.NullString `gorm:"size:71"`
}

func (fleetSnapshotPlanningHeader) TableName() string { return "fleet_operations" }

type fleetSnapshotPlanningLine struct {
	TargetIncarnation sql.NullInt64
}

func (fleetSnapshotPlanningLine) TableName() string { return "fleet_operation_lines" }

// NewFleetSnapshotPlanningSchema appends nullable checkpoint and identity columns
// to the existing tenant-purged tables. Previous-release inserts can omit them.
func NewFleetSnapshotPlanningSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270213000000",
		Migrate: func(tx *gorm.DB) error {
			return tx.AutoMigrate(&fleetSnapshotPlanningHeader{}, &fleetSnapshotPlanningLine{})
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("snapshot planning checkpoints cannot be removed during a rolling upgrade")
		},
	}
}
