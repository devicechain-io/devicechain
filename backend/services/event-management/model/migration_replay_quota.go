// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// NewReplayQuotaSchema adds the durable per-tenant reading quota shared by live ingest and
// dead-letter replay (replay_quota.go), and a separate durable allowance for replay dry runs
// on the existing per-tenant replay budget row.
//
// It only adds: three new tables and two nullable columns, so a pod of the previous release
// keeps reading and writing replay_budgets exactly as before (its reading_* columns stay, now
// unused). Each statement is its own short transaction and is written to be re-run, so a
// migration interrupted between statements replays from the top.
func NewReplayQuotaSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20261204120000",
		Migrate: func(tx *gorm.DB) error {
			for _, statement := range []string{
				`CREATE TABLE IF NOT EXISTS "event-management".replay_quota_accounts (
					tenant_id varchar(128) NOT NULL, generation bigint NOT NULL,
					rate_per_second double precision NOT NULL, burst double precision NOT NULL,
					free double precision NOT NULL, reserved bigint NOT NULL, refill_at timestamptz NOT NULL,
					pending_rate double precision, pending_burst double precision,
					PRIMARY KEY (tenant_id))`,
				`CREATE TABLE IF NOT EXISTS "event-management".replay_quota_reservations (
					tenant_id varchar(128) NOT NULL, id varchar(32) NOT NULL, request_id varchar(128) NOT NULL,
					holder varchar(200) NOT NULL, scope varchar(64) NOT NULL, generation bigint NOT NULL,
					tokens bigint NOT NULL, state text NOT NULL, spent bigint, close_reason text,
					created_at timestamptz NOT NULL, closed_at timestamptz,
					CONSTRAINT replay_quota_reservations_positive CHECK (tokens > 0),
					PRIMARY KEY (tenant_id, id), UNIQUE (tenant_id, request_id))`,
				`CREATE INDEX IF NOT EXISTS idx_replay_quota_reservations_open ON "event-management".replay_quota_reservations
					(tenant_id, holder) WHERE state = 'OPEN'`,
				`CREATE INDEX IF NOT EXISTS idx_replay_quota_reservations_closed ON "event-management".replay_quota_reservations
					(closed_at) WHERE state = 'CLOSED'`,
				// The NULL tenant marker, as on replay_cutoffs: a process holds reservations
				// for many tenants, so its fence belongs to none of them.
				`CREATE TABLE IF NOT EXISTS "event-management".replay_quota_holder_fences (
					holder varchar(200) NOT NULL, fenced_at timestamptz NOT NULL, tenant_id text,
					CONSTRAINT replay_quota_holder_fences_instance_scope CHECK (tenant_id IS NULL),
					PRIMARY KEY (holder))`,
				`ALTER TABLE "event-management".replay_budgets ADD COLUMN IF NOT EXISTS dry_run_at timestamptz,
					ADD COLUMN IF NOT EXISTS dry_run_tokens double precision`,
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

var _ = MigrationChain.Register(NewReplayQuotaSchema())
