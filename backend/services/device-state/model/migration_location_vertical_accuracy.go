// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"github.com/devicechain-io/dc-microservice/rdb"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewLocationVerticalAccuracySchema())

// NewLocationVerticalAccuracySchema adds the stated error of a last known elevation, and the
// time of the fix that stated it. Both are nullable without a default, so a pod of an older
// release keeps writing the table. Such a pod replaces a fix and leaves both columns behind;
// the time tells a reader that the error is not the new fix's.
//
// Running pods write this table in long transactions and read it, so the change takes its lock
// through rdb.AlterBusyTables: a plain ALTER would wait behind them with no limit, and hold back
// every read and write that came after it.
//
// The column types are literals here, not taken from the live model. Re-runnable.
func NewLocationVerticalAccuracySchema() *gormigrate.Migration {
	const locations = `"device-state".latest_locations`

	return &gormigrate.Migration{
		ID: "20270701000005",
		Migrate: func(db *gorm.DB) error {
			return rdb.AlterBusyTables(db.Statement.Context, db, rdb.AccessExclusive, []string{locations}, func(tx *gorm.DB) error {
				return tx.Exec(`ALTER TABLE ` + locations +
					` ADD COLUMN IF NOT EXISTS vertical_accuracy numeric(12,4), ADD COLUMN IF NOT EXISTS vertical_accuracy_at timestamptz;`).Error
			})
		},
		Rollback: func(tx *gorm.DB) error {
			return tx.Exec(`ALTER TABLE ` + locations +
				` DROP COLUMN IF EXISTS vertical_accuracy, DROP COLUMN IF EXISTS vertical_accuracy_at;`).Error
		},
	}
}
