// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewFleetOperationsOTAOpenIndexSchema())

// NewFleetOperationsOTAOpenIndexSchema adds the index the driver's firmware candidate query reads:
// the firmware operations that still hold evidence open, and nothing else. Every pass of every
// replica finds its firmware operations with a statement of its own, and without this index that
// statement reads every retained operation header to find the few firmware ones.
//
// NO SNAPSHOT STRUCT, deliberately, by this area's convention for index-only migrations: the DDL
// names every column and is the frozen snapshot. It is built CONCURRENTLY through buildProbeIndex,
// the helper this area uses for an index on a live table: it drops an invalid index that a failed
// or interrupted concurrent build left behind (IF NOT EXISTS would skip it for ever), so a replay
// from the top is safe.
func NewFleetOperationsOTAOpenIndexSchema() *gormigrate.Migration {
	const name = "ix_fleet_operations_ota_open"
	return &gormigrate.Migration{
		ID: "20270420000303",
		Migrate: func(tx *gorm.DB) error {
			if tx.Dialector.Name() != "postgres" {
				return nil
			}
			return buildProbeIndex(tx, name, `"device-management".fleet_operations`,
				`(tenant_id, id) WHERE kind = 'ota.assign' AND evidence = 'OPEN'`)
		},
		Rollback: func(tx *gorm.DB) error {
			if tx.Dialector.Name() != "postgres" {
				return nil
			}
			return dropProbeIndex(tx, name)
		},
	}
}
