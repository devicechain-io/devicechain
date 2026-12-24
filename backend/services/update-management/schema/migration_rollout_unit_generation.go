// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"database/sql"

	"github.com/devicechain-io/dc-microservice/rdb"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// The rollout targets' own snapshot of the one column this migration adds.
type targetUnitStamp struct {
	UnitGeneration sql.NullInt64 `gorm:"type:bigint"`
}

func (targetUnitStamp) TableName() string { return "update_rollout_targets" }

var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270420000204",
	Migrate: func(db *gorm.DB) error {
		add := func(tx *gorm.DB) error {
			if tx.Migrator().HasColumn(&targetUnitStamp{}, "UnitGeneration") {
				return nil
			}
			return tx.Migrator().AddColumn(&targetUnitStamp{}, "UnitGeneration")
		}
		if db.Dialector.Name() != "postgres" {
			return add(db)
		}
		return rdb.AlterBusyTable(db.Statement.Context, db, `"update-management".update_rollout_targets`, add)
	},
})
