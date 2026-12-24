// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewTenantCreationMigration())

// The migration owns the table and column shape it introduces. No default or
// backfill: an old tenant or an insert by an old pod has unknown history.
const tenantCreationColumn = `control_creation_pending boolean
	CONSTRAINT chk_iam_tenants_creation_restricted CHECK (NOT control_creation_pending OR NOT enabled)`

func NewTenantCreationMigration() *gormigrate.Migration {
	return &gormigrate.Migration{ID: "20270420000102", Migrate: func(db *gorm.DB) error {
		table := `"user-management".iam_tenants`
		if db.Dialector.Name() != "postgres" {
			if db.Migrator().HasColumn("iam_tenants", "control_creation_pending") {
				return nil
			}
			return db.Exec("ALTER TABLE iam_tenants ADD COLUMN " + tenantCreationColumn).Error
		}
		add := func(tx *gorm.DB) error {
			return tx.Exec("ALTER TABLE " + table + " ADD COLUMN IF NOT EXISTS " + tenantCreationColumn).Error
		}
		ctx, cancel := context.WithTimeout(db.Statement.Context, time.Minute)
		defer cancel()
		if _, open := db.Statement.ConnPool.(gorm.TxCommitter); open {
			return add(db.WithContext(ctx))
		}
		return rdb.AlterBusyTables(ctx, db, rdb.AccessExclusive, []string{table}, add)
	}}
}
