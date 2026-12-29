// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// Empty pins identify direct sends, including obligations written by old pods.
type gatewayDesiredSnapshot struct {
	GatewaySubject string
	FrameHash      string
}

func (gatewayDesiredSnapshot) expand(tx *gorm.DB) error {
	return tx.Exec(`ALTER TABLE ` + desiredObligationTable + `
 ADD COLUMN IF NOT EXISTS gateway_subject text NOT NULL DEFAULT '',
 ADD COLUMN IF NOT EXISTS frame_hash varchar(71) NOT NULL DEFAULT ''`).Error
}

var GatewayDesiredSchema = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270615000004",
	Migrate: func(db *gorm.DB) error {
		if db.Dialector.Name() != "postgres" {
			return nil
		}
		return rdb.AlterBusyTables(db.Statement.Context, db, rdb.AccessExclusive,
			[]string{desiredObligationTable}, gatewayDesiredSnapshot{}.expand)
	},
})
