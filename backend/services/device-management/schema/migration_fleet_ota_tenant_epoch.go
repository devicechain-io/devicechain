// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"database/sql"

	"github.com/devicechain-io/dc-microservice/rdb"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

type fleetOTATenantEpochColumn struct{ OTATenantEpoch sql.NullTime }

func (fleetOTATenantEpochColumn) TableName() string { return "fleet_operation_lines" }

var FleetOTATenantEpochSchema = &gormigrate.Migration{
	ID: "20270420000205",
	Migrate: func(db *gorm.DB) error {
		add := func(tx *gorm.DB) error {
			if tx.Migrator().HasColumn(&fleetOTATenantEpochColumn{}, "OTATenantEpoch") {
				return nil
			}
			return tx.Migrator().AddColumn(&fleetOTATenantEpochColumn{}, "OTATenantEpoch")
		}
		if db.Dialector.Name() == "postgres" {
			return rdb.AlterBusyTables(db.Statement.Context, db, rdb.AccessExclusive, []string{`"device-management".fleet_operation_lines`}, add)
		}
		return add(db)
	},
}

var _ = MigrationChain.Register(FleetOTATenantEpochSchema)
