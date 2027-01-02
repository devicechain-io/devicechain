// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// NewAuditStreamMigration is deliberately outside MigrationChain. Even empty
// tables block purge on older pods. Only prepare after the fleet rollout gate,
// on the instance database. Replaying preparation never changes capture mode.
func NewAuditStreamMigration() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270710000100",
		Migrate: func(db *gorm.DB) error {
			return db.Transaction(func(tx *gorm.DB) error {
				for _, ddl := range auditStreamSetupV1 {
					if err := tx.Exec(ddl).Error; err != nil {
						return err
					}
				}
				return nil
			})
		},
	}
}

var auditStreamSetupV1 = []string{
	`CREATE TABLE IF NOT EXISTS "user-management".audit_stream_pending (
		event_id bigint PRIMARY KEY,
		admitted_at timestamptz NOT NULL DEFAULT clock_timestamp()
	)`,
	`CREATE TABLE IF NOT EXISTS "user-management".audit_stream_state (
		singleton boolean PRIMARY KEY CHECK (singleton),
		started_at timestamptz,
		stopped_at timestamptz,
		generation bigint NOT NULL DEFAULT 0,
		batch_ids bigint[]
	)`,
	`ALTER TABLE "user-management".audit_stream_state
		ADD COLUMN IF NOT EXISTS destination text,
		ADD COLUMN IF NOT EXISTS revision bigint NOT NULL DEFAULT 0,
		ADD COLUMN IF NOT EXISTS tested_revision bigint`,
	`INSERT INTO "user-management".audit_stream_state (singleton) VALUES (true)
	 ON CONFLICT (singleton) DO NOTHING`,
	`CREATE OR REPLACE FUNCTION "user-management".queue_audit_v1() RETURNS trigger
	LANGUAGE plpgsql AS $$
	BEGIN
		INSERT INTO "user-management".audit_stream_pending (event_id) VALUES (NEW.id);
		RETURN NEW;
	END;
	$$`,
}
