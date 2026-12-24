// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"database/sql"

	"github.com/devicechain-io/dc-microservice/rdb"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// The two tables' own snapshots of the one column this migration adds.
type assignmentUnitStamp struct {
	UnitGeneration sql.NullInt64 `gorm:"type:bigint"`
}

func (assignmentUnitStamp) TableName() string { return "update_assignments" }

type receiptUnitStamp struct {
	UnitGeneration sql.NullInt64 `gorm:"type:bigint"`
}

func (receiptUnitStamp) TableName() string { return "ota_assignment_receipts" }

var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270420000203",
	Migrate: func(db *gorm.DB) error {
		// Nullable and re-runnable. On PostgreSQL both tables are altered under the shared lock
		// ladder, which bounds the wait behind writers old pods still run.
		if db.Dialector.Name() == "postgres" {
			return rdb.AlterBusyTables(db.Statement.Context, db, rdb.ShareRowExclusive,
				[]string{`"update-management".update_assignments`, `"update-management".ota_assignment_receipts`},
				func(tx *gorm.DB) error {
					for _, table := range []string{"update_assignments", "ota_assignment_receipts"} {
						if err := tx.Exec(`ALTER TABLE "update-management".` + table + ` ADD COLUMN IF NOT EXISTS unit_generation bigint`).Error; err != nil {
							return err
						}
					}
					return nil
				})
		}
		for _, model := range []any{&assignmentUnitStamp{}, &receiptUnitStamp{}} {
			if !db.Migrator().HasColumn(model, "UnitGeneration") {
				if err := db.Migrator().AddColumn(model, "UnitGeneration"); err != nil {
					return err
				}
			}
		}
		return nil
	},
})
