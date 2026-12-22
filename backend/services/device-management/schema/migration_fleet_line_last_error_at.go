// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"database/sql"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"

	"github.com/devicechain-io/dc-microservice/rdb"
)

var _ = MigrationChain.Register(NewFleetLineLastErrorAtSchema())

type fleetLineLastErrorStamp struct {
	LastErrorAt      sql.NullTime
	LastErrorAttempt sql.NullInt32
}

func (fleetLineLastErrorStamp) TableName() string { return "fleet_operation_lines" }

// NewFleetLineLastErrorAtSchema adds a retry timestamp and the attempt that recorded it.
// Both columns are nullable so older pods can still insert lines. The attempt number
// lets readers discard an obsolete timestamp when an older pod records another retry.
func NewFleetLineLastErrorAtSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270411000001",
		Migrate: func(db *gorm.DB) error {
			if db.Dialector.Name() == "postgres" {
				// Drain readers and writers once for both columns.
				return rdb.AlterBusyTables(db.Statement.Context, db, rdb.AccessExclusive, []string{`"device-management".fleet_operation_lines`}, func(tx *gorm.DB) error {
					return tx.Exec(`ALTER TABLE "device-management".fleet_operation_lines
						ADD COLUMN IF NOT EXISTS last_error_at timestamptz,
						ADD COLUMN IF NOT EXISTS last_error_attempt integer`).Error
				})
			}
			// SQLite only supports one ADD COLUMN per statement.
			stamp := &fleetLineLastErrorStamp{}
			for _, column := range []string{"LastErrorAt", "LastErrorAttempt"} {
				if !db.Migrator().HasColumn(stamp, column) {
					if err := db.Migrator().AddColumn(stamp, column); err != nil {
						return err
					}
				}
			}
			return nil
		},
	}
}
