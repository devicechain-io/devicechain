// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// NewReplayCoveragePendingHookSchema lets a replica hold a hook's declaration of a route as
// PENDING beside what its own census declares (replay_coverage.go), so a census taken before
// the replica applied the change can neither retire the route nor take back its class.
//
// It adds replay_coverage_replica_routes.hooked (false for every existing row, which is what
// each was: a census declaration), a binding column on the replica routes and the owner's routes
// (empty: no binding named), and widens the replica routes' primary key with hooked, in ONE
// statement, so an interrupted run leaves the old key or the new one and a replay from the top
// converges. A pod built before it (between unreleased builds only: no release carries the
// replica tables) fails its census upsert against the widened key, which is fail-closed. No pod
// of the previous release reads or writes the table. The DDL is this migration's own snapshot,
// not the live struct.
func NewReplayCoveragePendingHookSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20261210090000",
		Migrate: func(tx *gorm.DB) error {
			for _, statement := range []string{
				`ALTER TABLE "event-management".replay_coverage_replica_routes
					ADD COLUMN IF NOT EXISTS hooked boolean NOT NULL DEFAULT false`,
				`ALTER TABLE "event-management".replay_coverage_replica_routes
					ADD COLUMN IF NOT EXISTS binding varchar(200) NOT NULL DEFAULT ''`,
				`ALTER TABLE "event-management".replay_coverage_routes
					ADD COLUMN IF NOT EXISTS binding varchar(200) NOT NULL DEFAULT ''`,
				`ALTER TABLE "event-management".replay_coverage_replica_routes
					DROP CONSTRAINT IF EXISTS replay_coverage_replica_routes_pkey,
					ADD CONSTRAINT replay_coverage_replica_routes_pkey
						PRIMARY KEY (tenant_id, owner, replica, route_key, hooked)`,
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

var _ = MigrationChain.Register(NewReplayCoveragePendingHookSchema())
