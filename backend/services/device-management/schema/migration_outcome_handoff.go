// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

type outcomeRevisionColumns struct {
	OutcomeSources *datatypes.JSON
}

func (outcomeRevisionColumns) TableName() string { return "device_configuration_revisions" }

type outcomePostColumns struct {
	HandedAt *time.Time
}

func (outcomePostColumns) TableName() string { return "outcome_posts" }

var OutcomeHandoffSchema = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270615000009",
	Migrate: func(db *gorm.DB) error {
		for _, row := range []interface{ TableName() string }{outcomeRevisionColumns{}, outcomePostColumns{}} {
			add := func(tx *gorm.DB) error { return tx.AutoMigrate(row) }
			if db.Dialector.Name() == "postgres" {
				if err := rdb.AlterBusyTables(db.Statement.Context, db, rdb.AccessExclusive, []string{writerSchema + row.TableName()}, add); err != nil {
					return err
				}
			} else if err := add(db); err != nil {
				return err
			}
		}
		return nil
	},
})
