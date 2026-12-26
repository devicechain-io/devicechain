// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewFleetOperationsCommandsOpenIndexSchema())

// NewFleetOperationsCommandsOpenIndexSchema does for bulk commands what ix_fleet_operations_ota_open does
// for firmware: every driver pass finds the operations that still hold evidence open without reading the
// retained headers. Index-only and built concurrently, for the reasons given there.
func NewFleetOperationsCommandsOpenIndexSchema() *gormigrate.Migration {
	const name = "ix_fleet_operations_commands_open"
	return &gormigrate.Migration{
		ID: "20270601000112",
		Migrate: func(tx *gorm.DB) error {
			if tx.Dialector.Name() != "postgres" {
				return nil
			}
			return buildProbeIndex(tx, name, `"device-management".fleet_operations`,
				`(tenant_id, id) WHERE kind = 'commands.send' AND evidence = 'OPEN'`)
		},
		Rollback: func(tx *gorm.DB) error {
			if tx.Dialector.Name() != "postgres" {
				return nil
			}
			return dropProbeIndex(tx, name)
		},
	}
}
