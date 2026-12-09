// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// NewReplayCoverageSchema adds the replay coverage ledger (replay_coverage.go): the tenant's
// inventory revision, each owner's latest census, the declared routes and their proofs.
//
// It only adds tables, and nothing a pod of the previous release runs reads or writes them.
// Each table carries its own tenant_id, so the previous release's tenant purge already
// classifies and erases them (a table with a tenant column is swept directly), and the purge
// takes replay_quota_accounts first, as the ledger does. The DDL is this migration's own
// snapshot, not the live structs. Each statement is its own short transaction and is written to
// be re-run, so a migration interrupted between statements replays from the top.
func NewReplayCoverageSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20261209120000",
		Migrate: func(tx *gorm.DB) error {
			for _, statement := range []string{
				`CREATE TABLE IF NOT EXISTS "event-management".replay_coverage_inventories (
					tenant_id varchar(128) NOT NULL, revision bigint NOT NULL, updated_at timestamptz NOT NULL,
					CONSTRAINT replay_coverage_inventories_revision CHECK (revision >= 0),
					PRIMARY KEY (tenant_id))`,
				`CREATE TABLE IF NOT EXISTS "event-management".replay_coverage_owners (
					tenant_id varchar(128) NOT NULL, owner varchar(64) NOT NULL, revision bigint NOT NULL,
					taken_at timestamptz NOT NULL,
					PRIMARY KEY (tenant_id, owner))`,
				`CREATE TABLE IF NOT EXISTS "event-management".replay_coverage_routes (
					tenant_id varchar(128) NOT NULL, owner varchar(64) NOT NULL, route_key varchar(200) NOT NULL,
					class varchar(64) NOT NULL, bypassable boolean NOT NULL, declared_at timestamptz NOT NULL,
					PRIMARY KEY (tenant_id, owner, route_key))`,
				`CREATE TABLE IF NOT EXISTS "event-management".replay_coverage_proofs (
					tenant_id varchar(128) NOT NULL, owner varchar(64) NOT NULL, route_key varchar(200) NOT NULL,
					stream varchar(200) NOT NULL, stream_generation bigint NOT NULL,
					accounting_generation bigint NOT NULL, source_holder varchar(200) NOT NULL,
					first_sequence bigint NOT NULL, revision bigint NOT NULL,
					attested_at timestamptz NOT NULL, expires_at timestamptz NOT NULL,
					CONSTRAINT replay_coverage_proofs_positive CHECK (stream_generation > 0
						AND accounting_generation > 0 AND first_sequence > 0 AND revision > 0),
					PRIMARY KEY (tenant_id, owner, route_key))`,
				`CREATE INDEX IF NOT EXISTS idx_replay_coverage_proofs_stream ON "event-management".replay_coverage_proofs
					(tenant_id, stream)`,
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

var _ = MigrationChain.Register(NewReplayCoverageSchema())
