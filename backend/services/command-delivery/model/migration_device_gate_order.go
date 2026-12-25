// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewDeviceGateOrderSchema())

type deviceGateOrderSnapshot struct {
	RosterIncarnation sql.NullInt64
	RosterGeneration  sql.NullInt64
}

const deviceGateOrderTable = `"command-delivery".device_gates`

func (deviceGateOrderSnapshot) ddl() string {
	return "ALTER TABLE " + deviceGateOrderTable + `
 ADD COLUMN IF NOT EXISTS roster_incarnation bigint,
 ADD COLUMN IF NOT EXISTS roster_generation bigint`
}

func NewDeviceGateOrderSchema() *gormigrate.Migration {
	return &gormigrate.Migration{ID: "20270420000406", Migrate: func(db *gorm.DB) error {
		return rdb.AlterBusyTables(db.Statement.Context, db, rdb.AccessExclusive, []string{deviceGateOrderTable}, func(tx *gorm.DB) error {
			return tx.Exec(deviceGateOrderSnapshot{}.ddl()).Error
		})
	}}
}
