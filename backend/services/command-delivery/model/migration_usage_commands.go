// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270310120000",
	// The DDL below is unchanged; only its execution is bounded (withUsageLockBudget), so a
	// queued CREATE TRIGGER cannot hold admissions behind it. Not yet in a release.
	Migrate: withUsageLockBudget(func(db *gorm.DB) error {
		// The tables, the trigger and the first covered day become visible together.
		// CREATE TRIGGER takes a lock that conflicts with every command writer, so the
		// migration waits for in-flight admissions, and every INSERT after it, from a pod
		// of this release or an older one, is counted.
		return db.Transaction(func(tx *gorm.DB) error {
			for _, ddl := range usageCommandsDDL {
				if err := tx.Exec(ddl).Error; err != nil {
					return err
				}
			}
			return nil
		})
	}),
})

// usageCommandsDDL is this migration's own snapshot of the command admission counter,
// written as literals. Nothing here reads a live model, so the live readers
// (usage_commands.go) can change without rewriting what a fresh install builds; a later
// change to these tables is a new migration.
//
//   - usage_command_coverage holds ONE row: first_day, the first UTC day the trigger saw
//     from its start (the day after the migration ran, since that day was partly
//     uncounted), and sealed_through, the last UTC day whose count is final (NULL until
//     the first seal). It names no tenant, so the tenant purge lists it as exempt, one
//     release ahead of this migration.
//   - tenant_usage_commands holds one count per tenant per UTC admission day, and is swept
//     by the tenant purge through its tenant_id column.
//
// Every statement is re-runnable, and the coverage seed keeps its first value on a replay
// (ON CONFLICT DO NOTHING), so a replay never moves the first covered day past days the
// trigger did count.
var usageCommandsDDL = []string{
	`CREATE TABLE IF NOT EXISTS "command-delivery".usage_command_coverage (
		singleton boolean PRIMARY KEY CHECK (singleton),
		first_day date NOT NULL,
		sealed_through date
	)`,
	`CREATE TABLE IF NOT EXISTS "command-delivery".tenant_usage_commands (
		tenant_id varchar(128) NOT NULL,
		day date NOT NULL,
		count bigint NOT NULL CHECK (count >= 0),
		PRIMARY KEY (tenant_id, day)
	)`,
	`CREATE OR REPLACE FUNCTION "command-delivery".count_usage_commands() RETURNS trigger
		LANGUAGE plpgsql SET search_path TO pg_catalog AS $body$
	DECLARE
		admission_day date := (clock_timestamp() AT TIME ZONE 'UTC')::date;
	BEGIN
		INSERT INTO "command-delivery".tenant_usage_commands AS totals (tenant_id, day, count)
		SELECT tenant_id, admission_day, count(*) FROM usage_admitted_commands
		GROUP BY tenant_id ORDER BY tenant_id
		ON CONFLICT (tenant_id, day) DO UPDATE SET count = totals.count + EXCLUDED.count;
		RETURN NULL;
	END;
	$body$`,
	`CREATE OR REPLACE TRIGGER count_usage_commands AFTER INSERT ON "command-delivery".commands
		REFERENCING NEW TABLE AS usage_admitted_commands
		FOR EACH STATEMENT EXECUTE FUNCTION "command-delivery".count_usage_commands()`,
	`INSERT INTO "command-delivery".usage_command_coverage (singleton, first_day)
		VALUES (true, (clock_timestamp() AT TIME ZONE 'UTC')::date + 1)
		ON CONFLICT DO NOTHING`,
}
