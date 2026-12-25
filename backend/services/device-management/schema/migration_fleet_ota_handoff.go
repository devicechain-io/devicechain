// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"database/sql"

	"github.com/devicechain-io/dc-microservice/rdb"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

type fleetOTAHandoffColumns struct {
	OTASourceInstance  sql.NullString `gorm:"size:128"`
	OTAAssignmentToken sql.NullString `gorm:"size:128"`
	OTAAttemptToken    sql.NullString `gorm:"size:128"`
}

func (fleetOTAHandoffColumns) TableName() string { return "fleet_operation_lines" }

var _ = MigrationChain.Register(NewFleetOTAHandoffSchema())

func NewFleetOTAHandoffSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270420000001",
		Migrate: func(db *gorm.DB) error {
			const table = `"device-management".fleet_operation_lines`
			add := func(tx *gorm.DB) error {
				row := &fleetOTAHandoffColumns{}
				for _, column := range []string{"OTASourceInstance", "OTAAssignmentToken", "OTAAttemptToken"} {
					if !tx.Migrator().HasColumn(row, column) {
						if err := tx.Migrator().AddColumn(row, column); err != nil {
							return err
						}
					}
				}
				return nil
			}
			if db.Dialector.Name() != "postgres" {
				return add(db)
			}
			if err := rdb.AlterBusyTables(db.Statement.Context, db, rdb.AccessExclusive, []string{table}, add); err != nil {
				return err
			}
			return db.Exec("CREATE INDEX IF NOT EXISTS ix_fleet_ota_pending ON " + table +
				" (tenant_id, operation_id, next_attempt_at NULLS FIRST, id) WHERE posting = 'DISPATCHING' AND redacted_at IS NULL").Error
		},
	}
}
