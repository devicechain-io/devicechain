// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewCredentialReplacementGenerationSchema())

type credentialGenerationSnapshot struct {
	ReplacementGeneration *int64
}

func (credentialGenerationSnapshot) ddl() string {
	return `ALTER TABLE "device-management".device_credentials
 ADD COLUMN IF NOT EXISTS replacement_generation bigint`
}

// Leave old rows and old-writer inserts unclassified. Even a disabled
// credential can predate the current unit, so a backfill here is unsafe.
func NewCredentialReplacementGenerationSchema() *gormigrate.Migration {
	install := func(tx *gorm.DB) error {
		return tx.Exec(credentialGenerationSnapshot{}.ddl()).Error
	}
	m := ownerMigration("20270414000201", install)
	m.Migrate = func(db *gorm.DB) error {
		if db.Dialector.Name() == "sqlite" {
			return nil
		}
		return rdb.AlterBusyTables(db.Statement.Context, db, rdb.AccessExclusive,
			[]string{writerSchema + "device_credentials"}, install)
	}
	return m
}
