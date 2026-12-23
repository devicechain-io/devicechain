// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"database/sql"

	"github.com/devicechain-io/dc-microservice/rdb"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(newUploadLeaseIDSchema())

func newUploadLeaseIDSchema() *gormigrate.Migration {
	// The local name resolves to the existing artifacts table under the area's namer.
	// The nullable column leaves existing claims usable by the replica that made them.
	type artifact struct {
		UploadLeaseID sql.NullString `gorm:"type:text"`
	}
	return &gormigrate.Migration{
		ID: "20270416000001",
		Migrate: func(tx *gorm.DB) error {
			if tx.Migrator().HasColumn(&artifact{}, "UploadLeaseID") {
				return nil
			}
			if tx.Dialector.Name() == "postgres" {
				// Drain readers and writers once, bounded by the shared lock ladder.
				return rdb.AlterBusyTables(tx.Statement.Context, tx, rdb.AccessExclusive, []string{`"update-management".artifacts`}, func(tx *gorm.DB) error {
					return tx.Exec(`ALTER TABLE "update-management".artifacts ADD COLUMN IF NOT EXISTS upload_lease_id text`).Error
				})
			}
			return tx.Migrator().AddColumn(&artifact{}, "UploadLeaseID")
		},
		Rollback: func(tx *gorm.DB) error {
			return tx.Migrator().DropColumn(&artifact{}, "UploadLeaseID")
		},
	}
}
