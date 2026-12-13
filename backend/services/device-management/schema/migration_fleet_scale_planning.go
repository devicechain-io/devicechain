// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"database/sql"
	"errors"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewFleetScalePlanningSchema())

type fleetScalePlanningHeader struct {
	PlanningSpec sql.NullString `gorm:"type:text"`
}

func (fleetScalePlanningHeader) TableName() string { return "fleet_operations" }

type fleetScalePlanningRuntime struct {
	VerifiedCursor sql.NullInt32
	VerifiedDigest sql.NullString `gorm:"type:text"`
	CleanupPending bool           `gorm:"not null;default:false"`
}

func (fleetScalePlanningRuntime) TableName() string { return "fleet_operation_runtime" }

// NewFleetScalePlanningSchema leaves existing plans without a spec or verification
// checkpoint. Commit each table separately so a replay never holds the header's
// DDL lock while waiting for an older writer on the runtime table.
func NewFleetScalePlanningSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270219000000",
		Migrate: func(db *gorm.DB) error {
			for _, table := range []any{&fleetScalePlanningHeader{}, &fleetScalePlanningRuntime{}} {
				if err := db.Transaction(func(tx *gorm.DB) error { return tx.AutoMigrate(table) }); err != nil {
					return err
				}
			}
			return nil
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("scale planning checkpoints cannot be removed during a rolling upgrade")
		},
	}
}
