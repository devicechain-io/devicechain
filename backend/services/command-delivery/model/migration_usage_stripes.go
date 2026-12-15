// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(&gormigrate.Migration{
	ID:      "20270311120000",
	Migrate: withUsageLockBudget(installUsageStripes),
})

// Bound each attempt independently. A pending CREATE TRIGGER otherwise
// blocks new admissions while it waits for an earlier writer to commit.
// Both usage migrations (20270310120000 and this one) register through it, so
// the chain carries the bounded functions itself: Migrations stays exactly what
// MigrationChain assembles, which the migration-chains check requires.
func withUsageLockBudget(migrate func(*gorm.DB) error) func(*gorm.DB) error {
	return func(db *gorm.DB) error {
		for attempt := 0; ; attempt++ {
			err := db.Transaction(func(tx *gorm.DB) error {
				if err := setUsageTimeouts(tx); err != nil {
					return err
				}
				return migrate(tx)
			})
			var pgErr *pgconn.PgError
			if attempt == 4 || !errors.As(err, &pgErr) || pgErr.Code != "55P03" {
				return err
			}
			select {
			case <-db.Statement.Context.Done():
				return db.Statement.Context.Err()
			case <-time.After(100 * time.Millisecond << attempt):
			}
		}
	}
}

// Bound both the wait for a lock and its retention if the client freezes
// between statements (including between CREATE TRIGGER and COMMIT).
func setUsageTimeouts(tx *gorm.DB) error {
	for _, stmt := range []string{
		`SET LOCAL lock_timeout = '250ms'`,
		`SET LOCAL statement_timeout = '1s'`,
		`SET LOCAL idle_in_transaction_session_timeout = '1s'`,
	} {
		if err := tx.Exec(stmt).Error; err != nil {
			return err
		}
	}
	return nil
}

// Admission and sealing share this migration's private snapshot. Backend
// PIDs are distinct for concurrent writers and can safely be reused later.
type usageCommandStripe20270311 struct {
	TenantId string    `gorm:"type:varchar(128);primaryKey"`
	Day      time.Time `gorm:"type:date;primaryKey"`
	Writer   int32     `gorm:"type:integer;primaryKey;autoIncrement:false"`
	Count    int64     `gorm:"not null;check:tenant_usage_command_stripes_count_check,count >= 0"`
}

func (usageCommandStripe20270311) TableName() string {
	return "tenant_usage_command_stripes"
}

func installUsageStripes(tx *gorm.DB) error {
	stripe := &usageCommandStripe20270311{}
	if !tx.Migrator().HasTable(stripe) {
		if err := tx.Migrator().CreateTable(stripe); err != nil {
			return err
		}
	}
	// Keep the existing statement trigger and transition table. Replacing
	// its function redirects even old pods without touching their INSERTs.
	if err := tx.Exec(`CREATE OR REPLACE FUNCTION "command-delivery".count_usage_commands() RETURNS trigger
		LANGUAGE plpgsql SET search_path TO pg_catalog AS $body$
	DECLARE
		admission_day date := (clock_timestamp() AT TIME ZONE 'UTC')::date;
	BEGIN
		INSERT INTO "command-delivery".tenant_usage_command_stripes AS totals (tenant_id, day, writer, count)
		SELECT tenant_id, admission_day, pg_backend_pid(), count(*) FROM usage_admitted_commands
		GROUP BY tenant_id ORDER BY tenant_id
		ON CONFLICT (tenant_id, day, writer) DO UPDATE SET count = totals.count + EXCLUDED.count;
		RETURN NULL;
	END;
	$body$`).Error; err != nil {
		return err
	}
	// Both generations advance coverage under SHARE. Fold only closed days
	// into the original totals in that same transaction, preserving any
	// pre-upgrade counts. A rollback restores the stripes for the next pass.
	if err := tx.Exec(`CREATE OR REPLACE FUNCTION "command-delivery".seal_usage_commands() RETURNS trigger
		LANGUAGE plpgsql SET search_path TO pg_catalog AS $body$
	BEGIN
		WITH closed AS (
			DELETE FROM "command-delivery".tenant_usage_command_stripes
			WHERE day <= NEW.sealed_through RETURNING tenant_id, day, count
		)
		INSERT INTO "command-delivery".tenant_usage_commands AS totals (tenant_id, day, count)
		SELECT tenant_id, day, sum(count) FROM closed GROUP BY tenant_id, day
		ON CONFLICT (tenant_id, day) DO UPDATE SET count = totals.count + EXCLUDED.count;
		RETURN NEW;
	END;
	$body$`).Error; err != nil {
		return err
	}
	return tx.Exec(`CREATE OR REPLACE TRIGGER seal_usage_commands BEFORE UPDATE OF sealed_through ON "command-delivery".usage_command_coverage
		FOR EACH ROW EXECUTE FUNCTION "command-delivery".seal_usage_commands()`).Error
}
