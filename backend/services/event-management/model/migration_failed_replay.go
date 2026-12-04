// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"

	"github.com/devicechain-io/dc-microservice/rdb"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// NewReplayGuardsSchema extends the replay journal and records coverage per broker
// stream incarnation. It is safe to resume after any statement succeeds.
func NewReplayGuardsSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20261203000001",
		Migrate: func(tx *gorm.DB) error {
			// The NULL tenant marker lets the catalog classify these global rows
			// during a rolling upgrade. No tenant purge predicate can match them.
			for _, statement := range []string{
				`ALTER TABLE "event-management".events ADD COLUMN IF NOT EXISTS device_incarnation bigint NOT NULL DEFAULT 0`,
				`ALTER TABLE "event-management".replay_items ADD COLUMN IF NOT EXISTS device_incarnation bigint,
					ADD COLUMN IF NOT EXISTS event_id bytea, ADD COLUMN IF NOT EXISTS event_occurred_time timestamptz`,
				`ALTER TABLE "event-management".replay_budgets ADD COLUMN IF NOT EXISTS admission_at timestamptz,
					ADD COLUMN IF NOT EXISTS admission_tokens double precision`,
				`CREATE TABLE IF NOT EXISTS "event-management".replay_cutoffs (
					route text NOT NULL, generation bigint NOT NULL, last_sequence bigint NOT NULL, tenant_id text,
					CONSTRAINT replay_cutoffs_instance_scope CHECK (tenant_id IS NULL),
					PRIMARY KEY (route, generation))`,
			} {
				err := tx.Transaction(func(step *gorm.DB) error {
					if err := step.Exec("SET LOCAL lock_timeout = '2s'").Error; err != nil {
						return err
					}
					if err := step.Exec("SET LOCAL statement_timeout = '30s'").Error; err != nil {
						return err
					}
					return step.Exec(statement).Error
				})
				if err != nil {
					return err
				}
			}
			return nil
		},
	}
}

func NewFailedReplaySchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20261202001613",
		Migrate: func(tx *gorm.DB) error {
			for _, statement := range []string{
				`ALTER TABLE "event-management".failed_event_records ADD COLUMN IF NOT EXISTS archive_time_nanos bigint`,
				`CREATE TABLE IF NOT EXISTS "event-management".replay_jobs (
					tenant_id varchar(128) NOT NULL, id varchar(32) NOT NULL, request_id varchar(128) NOT NULL,
					selectors text NOT NULL, actor text NOT NULL, truncated boolean NOT NULL, created_at timestamptz NOT NULL,
					PRIMARY KEY (id), UNIQUE (tenant_id, request_id))`,
				`CREATE TABLE IF NOT EXISTS "event-management".replay_items (
					tenant_id varchar(128) NOT NULL, job_id varchar(32) NOT NULL, position integer NOT NULL,
					failure_id varchar(128) NOT NULL, status text NOT NULL, detail_code text NOT NULL,
					original_reason integer, new_reason integer, generation bigint NOT NULL, claim_until timestamptz NOT NULL,
					PRIMARY KEY (job_id, position))`,
				`CREATE INDEX IF NOT EXISTS idx_replay_items_pending ON "event-management".replay_items
					(tenant_id, claim_until) WHERE status = 'PENDING'`,
				`CREATE INDEX IF NOT EXISTS idx_replay_items_recovered ON "event-management".replay_items
					(tenant_id, failure_id) WHERE status IN ('REPLAYED', 'DUPLICATE')`,
				`CREATE TABLE IF NOT EXISTS "event-management".replay_budgets (
					tenant_id varchar(128) PRIMARY KEY, attempt_at timestamptz, attempt_tokens double precision,
					reading_at timestamptz, reading_tokens double precision)`,
				`CREATE TABLE IF NOT EXISTS "event-management".replay_receipts (
					tenant_id varchar(128) NOT NULL, incarnation bigint NOT NULL, source varchar(128) NOT NULL,
					created_at timestamptz NOT NULL, PRIMARY KEY (tenant_id, incarnation, source))`,
				`CREATE INDEX IF NOT EXISTS idx_replay_receipts_created ON "event-management".replay_receipts (created_at)`,
			} {
				if err := tx.Exec(statement).Error; err != nil {
					return err
				}
			}
			return nil
		},
		Rollback: func(tx *gorm.DB) error {
			if err := tx.Exec(`DROP TABLE IF EXISTS "event-management".replay_items, "event-management".replay_jobs,
				"event-management".replay_budgets, "event-management".replay_receipts`).Error; err != nil {
				return err
			}
			return tx.Exec(`ALTER TABLE "event-management".failed_event_records DROP COLUMN IF EXISTS archive_time_nanos`).Error
		},
	}
}

var replayAltIDKey = deviceAltIdKeySnapshot{
	table:    "events",
	name:     "idx_events_incarnation_alt_id",
	columns:  "tenant_id, device_token, device_incarnation, alt_id, occurred_time",
	where:    "alt_id IS NOT NULL",
	replaces: "idx_events_tenant_device_alt_id",
}

const replayAltIDManualAdvice = `Before enabling replay again, build the index on the event-store primary in a maintenance window. ` +
	`Run DROP INDEX IF EXISTS "event-management".idx_events_incarnation_alt_id; ` +
	`CREATE UNIQUE INDEX idx_events_incarnation_alt_id ON "event-management".events ` +
	`(tenant_id, device_token, device_incarnation, alt_id, occurred_time) WHERE alt_id IS NOT NULL. ` +
	`Preview startup validates the replacement and removes the old index`

// PrepareReplayAltIDKey runs only during Preview enablement. TimescaleDB does
// not support concurrent unique index creation on a hypertable. Use the same
// bounded build and catalog checks as the earlier alternate-ID migration.
func PrepareReplayAltIDKey(ctx context.Context, manager *rdb.RdbManager) error {
	key := rdb.AdvisoryLockKey("event-management/replay-alt-id-key")
	acquired, err := manager.TryAdvisoryLockSession(ctx, key, func(db *gorm.DB) error {
		return replaceAltIdKey(db, timeLeadingKeysDefaultTiming, replayAltIDKey, replayAltIDManualAdvice)
	})
	if err != nil {
		return err
	}
	if !acquired {
		return errors.New("another replica is preparing the failed-event replay index")
	}
	return nil
}

var _ = MigrationChain.Register(NewFailedReplaySchema())
var _ = MigrationChain.Register(NewReplayGuardsSchema())
