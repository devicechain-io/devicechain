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

const tenantTokenMigrationID = "20270420000101"

var _ = MigrationChain.Register(NewTenantTokenMigration())

type tokenTenantSnapshot struct {
	Token, PurgeState string
	PurgeEpoch        *time.Time
}

func (tokenTenantSnapshot) TableName() string { return "iam_tenants" }

type tokenPurgeSnapshot struct {
	Token       string
	Epoch       time.Time
	CompletedAt *time.Time
}

func (tokenPurgeSnapshot) TableName() string { return "iam_tenant_purges" }

// Keep a unique reservation for every folded token ever allocated. The unique
// index arbitrates even if an older writer has a fixed transaction snapshot.
// The journal and local fences also guard against incomplete restores.
func NewTenantTokenMigration() *gormigrate.Migration {
	return &gormigrate.Migration{ID: tenantTokenMigrationID, Migrate: func(db *gorm.DB) error {
		if db.Dialector.Name() != "postgres" {
			return nil
		}
		ctx, cancel := context.WithTimeout(db.Statement.Context, time.Minute)
		defer cancel()
		const area = `"user-management".`
		tables := []string{area + tokenTenantSnapshot{}.TableName(), area + tokenPurgeSnapshot{}.TableName(), area + "purged_tenants"}
		install := func(tx *gorm.DB) error {
			for _, stmt := range tokenGuardDDL {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		}
		if _, open := db.Statement.ConnPool.(gorm.TxCommitter); open {
			return install(db.WithContext(ctx)) // provider bootstrap owns the transaction
		}
		return rdb.AlterBusyTables(ctx, db, rdb.ShareRowExclusive, tables, install)
	}}
}

// TenantTokenRetiredState identifies the guard refusal to newer writers.
const TenantTokenRetiredState = "PT001"

// The permanently empty tenant_id lets older purgers classify this table.
var tokenGuardDDL = []string{
	`CREATE TABLE IF NOT EXISTS "user-management".iam_tenant_token_reservations (
		token varchar COLLATE "C" PRIMARY KEY,
		tenant_id varchar CHECK (tenant_id IS NULL)
	)`,
	`INSERT INTO "user-management".iam_tenant_token_reservations (token)
	SELECT lower(token COLLATE "C") FROM "user-management".iam_tenants
	UNION SELECT lower(token COLLATE "C") FROM "user-management".iam_tenant_purges
	UNION SELECT lower(token COLLATE "C") FROM "user-management".purged_tenants
	ON CONFLICT DO NOTHING`,
	`CREATE OR REPLACE FUNCTION "user-management".guard_tenant_token()
RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE folded text;
        allocated boolean;
BEGIN
    IF TG_OP = 'UPDATE' AND OLD.token IS NOT DISTINCT FROM NEW.token THEN
        RETURN NEW;
    ELSIF TG_TABLE_NAME IN ('iam_tenant_purges', 'iam_tenant_token_reservations') THEN
        RAISE EXCEPTION 'tenant token history must be retained';
    ELSIF TG_OP = 'DELETE' AND OLD.purge_state = 'purging'
        AND EXISTS (SELECT FROM "user-management".iam_tenant_purges
            WHERE token = OLD.token AND epoch = OLD.purge_epoch AND completed_at IS NOT NULL) THEN
        RETURN OLD;
    ELSIF TG_OP <> 'INSERT' THEN
        RAISE EXCEPTION 'tenant tokens must be retained';
    END IF;
    folded := lower(NEW.token COLLATE "C");
    INSERT INTO "user-management".iam_tenant_token_reservations (token)
        VALUES (folded) ON CONFLICT DO NOTHING;
    allocated := FOUND;

    -- Lock the exact live row and let its ordinary unique index answer a retry.
    PERFORM FROM "user-management".iam_tenants
        WHERE token = NEW.token AND purge_state IS DISTINCT FROM 'purging' FOR SHARE;
    IF FOUND THEN
        RETURN NEW;
    END IF;

    IF NOT EXISTS (SELECT FROM "user-management".iam_tenant_purges WHERE lower(token COLLATE "C") = folded)
        AND NOT EXISTS (SELECT FROM "user-management".purged_tenants WHERE lower(token COLLATE "C") = folded)
        AND NOT EXISTS (SELECT FROM "user-management".iam_tenants
            WHERE lower(token COLLATE "C") = folded AND purge_state = 'purging') THEN
        IF EXISTS (SELECT FROM "user-management".iam_tenants WHERE lower(token COLLATE "C") = folded) THEN
            RAISE EXCEPTION 'A tenant uses this token with different capitalization. Choose another token.';
        END IF;
        IF allocated THEN
            RETURN NEW;
        END IF;
    END IF;
    RAISE EXCEPTION 'This token was used by a deleted tenant. Choose another token for the new tenant. The display name can stay the same.' USING ERRCODE = '` + TenantTokenRetiredState + `';
END;
$$`,
	`CREATE OR REPLACE TRIGGER guard_tenant_token BEFORE INSERT OR DELETE OR UPDATE OF token ON "user-management".iam_tenants
FOR EACH ROW EXECUTE FUNCTION "user-management".guard_tenant_token()`,
	`CREATE OR REPLACE TRIGGER retain_tenant_token BEFORE DELETE OR UPDATE OF token ON "user-management".iam_tenant_purges
FOR EACH ROW EXECUTE FUNCTION "user-management".guard_tenant_token()`,
	`CREATE OR REPLACE TRIGGER retain_tenant_token_reservation BEFORE DELETE OR UPDATE OF token ON "user-management".iam_tenant_token_reservations
FOR EACH ROW EXECUTE FUNCTION "user-management".guard_tenant_token()`,
}
