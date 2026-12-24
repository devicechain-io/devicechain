// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql"
	"errors"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

type commandReissueSnapshot struct{ ReissuedFromID sql.NullInt64 }

func (commandReissueSnapshot) TableName() string { return "command_units" }

var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270420000403",
	Migrate: func(db *gorm.DB) error {
		return rdb.AlterBusyTables(db.Statement.Context, db, rdb.AccessExclusive, []string{`"command-delivery".command_units`}, func(tx *gorm.DB) error {
			m := tx.Migrator()
			if m.HasColumn(&commandReissueSnapshot{}, "ReissuedFromID") {
				return nil
			}
			return m.AddColumn(&commandReissueSnapshot{}, "ReissuedFromID")
		})
	},
	Rollback: func(*gorm.DB) error { return errors.New("cannot discard command reissue ancestry") },
})
