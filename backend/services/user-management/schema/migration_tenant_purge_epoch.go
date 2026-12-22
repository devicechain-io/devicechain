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

var _ = MigrationChain.Register(NewTenantPurgeEpochMigration())

type purgeEpochTenantSnapshot struct {
	Token, PurgeState string
	PurgeEpoch        *time.Time
}

func (purgeEpochTenantSnapshot) TableName() string { return "iam_tenants" }

type purgeEpochRecordSnapshot struct {
	Token string
	Epoch time.Time
}

func (purgeEpochRecordSnapshot) TableName() string { return "iam_tenant_purges" }

// A v1.18 writer inserts its original timestamp after the UPDATE and ignores
// conflicts. Rewriting the tenant timestamp would split the two records. Refuse
// the cut instead, leaving an already open purge free to resume at its own epoch.
func NewTenantPurgeEpochMigration() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270415000104",
		Migrate: func(db *gorm.DB) error {
			if db.Dialector.Name() != "postgres" {
				return nil
			}
			ctx, cancel := context.WithTimeout(db.Statement.Context, time.Minute)
			defer cancel()
			const area = `"user-management".`
			tenants := area + purgeEpochTenantSnapshot{}.TableName()
			ledger := area + purgeEpochRecordSnapshot{}.TableName()
			install := func(tx *gorm.DB) error {
				if err := tx.Exec(`CREATE OR REPLACE FUNCTION "user-management".guard_tenant_purge_epoch()
RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.purge_epoch IS NULL OR NEW.purge_epoch <= (
        SELECT max(epoch) FROM ` + ledger + ` WHERE token = NEW.token
    ) THEN
        RAISE EXCEPTION 'tenant purge epoch must advance' USING ERRCODE = '23514';
    END IF;
    RETURN NEW;
END;
$$`).Error; err != nil {
					return err
				}
				return tx.Exec(`CREATE OR REPLACE TRIGGER guard_tenant_purge_epoch
BEFORE UPDATE ON ` + tenants + ` FOR EACH ROW
WHEN (NEW.purge_state = 'purging' AND OLD.purge_state IS DISTINCT FROM NEW.purge_state)
EXECUTE FUNCTION "user-management".guard_tenant_purge_epoch()`).Error
			}
			// Provider bootstrap fences the entire chain in one transaction.
			// Keep the DDL inside it so lease loss rolls everything back.
			if _, open := db.Statement.ConnPool.(gorm.TxCommitter); open {
				return install(db.WithContext(ctx))
			}
			return rdb.AlterBusyTable(ctx, db, tenants, install)
		},
	}
}
