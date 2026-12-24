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

type campaignUnitSnapshot struct {
	PlannedDeviceID       sql.NullInt64
	PlannedUnitGeneration sql.NullInt64
}

func (campaignUnitSnapshot) TableName() string { return "campaign_elements" }

var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270420000401",
	Migrate: func(db *gorm.DB) error {
		return rdb.AlterBusyTables(db.Statement.Context, db, rdb.AccessExclusive, []string{`"command-delivery".campaign_elements`}, func(tx *gorm.DB) error {
			m := tx.Migrator()
			for _, field := range []string{"PlannedDeviceID", "PlannedUnitGeneration"} {
				if !m.HasColumn(&campaignUnitSnapshot{}, field) {
					if err := m.AddColumn(&campaignUnitSnapshot{}, field); err != nil {
						return err
					}
				}
			}
			return nil
		})
	},
	Rollback: func(*gorm.DB) error { return errors.New("cannot discard planned command targets") },
})
