// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// NewReplayCoverageReplicaSchema makes the coverage ledger's census per replica
// (replay_coverage.go): each replica's latest census and lease, and the routes it declares. An
// owner's route set becomes the union of its replicas' sets, so a new pod's census in a rolling
// upgrade no longer retires a route an old pod still serves.
//
// It only adds tables, and nothing a pod of the previous release runs reads or writes them. Each
// carries its own tenant_id, so the previous release's tenant purge already classifies and erases
// them (a table with a tenant column is swept directly), and the purge takes
// replay_quota_accounts first, as the ledger does. replay_coverage_owners, which the per-owner
// census wrote, is left as it is; nothing reads or writes it any more. The DDL is this
// migration's own snapshot, not the live structs. Each statement is its own short transaction
// and is written to be re-run, so a migration interrupted between statements replays from the
// top.
func NewReplayCoverageReplicaSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20261209180000",
		Migrate: func(tx *gorm.DB) error {
			for _, statement := range []string{
				`CREATE TABLE IF NOT EXISTS "event-management".replay_coverage_replicas (
					tenant_id varchar(128) NOT NULL, owner varchar(64) NOT NULL, replica varchar(200) NOT NULL,
					incarnation bigint NOT NULL, revision bigint NOT NULL,
					taken_at timestamptz NOT NULL, expires_at timestamptz NOT NULL,
					CONSTRAINT replay_coverage_replicas_positive CHECK (incarnation > 0 AND revision > 0),
					PRIMARY KEY (tenant_id, owner, replica))`,
				`CREATE TABLE IF NOT EXISTS "event-management".replay_coverage_replica_routes (
					tenant_id varchar(128) NOT NULL, owner varchar(64) NOT NULL, replica varchar(200) NOT NULL,
					route_key varchar(200) NOT NULL, class varchar(64) NOT NULL, bypassable boolean NOT NULL,
					PRIMARY KEY (tenant_id, owner, replica, route_key))`,
				`CREATE INDEX IF NOT EXISTS idx_replay_coverage_replica_routes_route
					ON "event-management".replay_coverage_replica_routes (tenant_id, owner, route_key)`,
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

var _ = MigrationChain.Register(NewReplayCoverageReplicaSchema())
