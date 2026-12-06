// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"fmt"
	"slices"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewRolloutFenceEpochsMigration())

type rolloutEpochColumnSnapshot struct {
	Name     string
	Type     string
	Required bool
}

type rolloutEpochTableSnapshot struct {
	Name    string
	Columns []rolloutEpochColumnSnapshot
}

var rolloutEpochTables = []rolloutEpochTableSnapshot{
	{"raise_operations", []rolloutEpochColumnSnapshot{
		{"epoch", "bigint", true},
		{"targets", "jsonb", true},
		{"state", "text", true},
	}},
	{"write_guards", []rolloutEpochColumnSnapshot{
		{"area", "text", true},
		{"name", "text", true},
		{"protected_table", "regclass", true},
		{"ack_epoch", "bigint", false},
	}},
}

// NewRolloutFenceEpochsMigration verifies the appended objects that dcctl
// installs as the private schema owner before the migration job.
func NewRolloutFenceEpochsMigration() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20261204020000",
		Migrate: func(db *gorm.DB) error {
			if db.Dialector.Name() != "postgres" {
				return nil
			}
			var installed bool
			if err := db.Raw("SELECT pg_catalog.to_regnamespace('dc_rollout_fence') IS NOT NULL").Row().Scan(&installed); err != nil || !installed {
				return err
			}
			for _, table := range rolloutEpochTables {
				var columns []rolloutEpochColumnSnapshot
				err := db.Raw(`SELECT a.attname AS name, pg_catalog.format_type(a.atttypid, a.atttypmod) AS type,
					a.attnotnull AS required
				FROM pg_catalog.pg_namespace AS n
				JOIN pg_catalog.pg_class AS c ON c.relnamespace = n.oid AND c.relowner = n.nspowner
				JOIN pg_catalog.pg_attribute AS a ON a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped
				WHERE n.nspname = 'dc_rollout_fence' AND c.relkind = 'r' AND c.relname = ?`, table.Name).Scan(&columns).Error
				if err != nil {
					return err
				}
				for _, column := range table.Columns {
					if !slices.Contains(columns, column) {
						return fmt.Errorf("rollout fence: private table %s must have the epoch column %s installed by dcctl", table.Name, column.Name)
					}
				}
			}
			return nil
		},
	}
}
