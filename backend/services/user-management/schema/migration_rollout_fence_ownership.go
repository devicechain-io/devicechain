// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"errors"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewRolloutFenceOwnershipMigration())

// NewRolloutFenceOwnershipMigration verifies the schema created by dcctl before
// the user-management migration job. External PostgreSQL installs may omit the
// private schema until they provision the fence.
func NewRolloutFenceOwnershipMigration() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20261204010000",
		Migrate: func(db *gorm.DB) error {
			if db.Dialector.Name() != "postgres" {
				return nil
			}
			var owned bool
			err := db.Raw(`SELECT NOT EXISTS (
				SELECT FROM pg_catalog.pg_namespace AS n
				WHERE n.nspname = 'dc_rollout_fence' AND (
					SELECT count(*) FROM pg_catalog.pg_class AS c
					WHERE c.relnamespace = n.oid AND c.relowner = n.nspowner AND c.relkind = 'r'
						AND c.relname IN ('rollout_protocol_floors', 'rollout_protocol_advertisements',
							'fence_state', 'writer_generations')
				) <> 4
			)`).Row().Scan(&owned)
			if err != nil {
				return err
			}
			if !owned {
				return errors.New("rollout fence: private tables must be created by the fence schema owner")
			}
			return nil
		},
	}
}
