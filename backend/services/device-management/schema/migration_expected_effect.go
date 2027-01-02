// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"github.com/devicechain-io/dc-microservice/rdb"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

type commandEffectSnapshot struct {
	ExpectedEffect *datatypes.JSON
}

func (commandEffectSnapshot) TableName() string { return "command_definitions" }

var ExpectedEffectSchema = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270715000101",
	Migrate: func(db *gorm.DB) error {
		snapshot := &commandEffectSnapshot{}
		add := func(tx *gorm.DB) error {
			if tx.Migrator().HasColumn(snapshot, "ExpectedEffect") {
				return nil
			}
			return tx.Migrator().AddColumn(snapshot, "ExpectedEffect")
		}
		if db.Dialector.Name() == "postgres" {
			return rdb.AlterBusyTables(db.Statement.Context, db, rdb.AccessExclusive, []string{writerSchema + "command_definitions"}, add)
		}
		return add(db)
	},
})
