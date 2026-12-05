// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewDeviceOwnerProbeIndexSchema())

// deviceOwnerProbeIndexSnapshot describes only the columns the index definition uses.
type deviceOwnerProbeIndexSnapshot struct {
	ID       uint
	TenantId string
}

func (deviceOwnerProbeIndexSnapshot) TableName() string {
	return `"device-management".devices`
}

// deviceOwnerProbeIndex is every device of a tenant, soft-deleted ones included (a soft-deleted
// device still owns its attribute rows), in id order. The orphan probes anti-join a tenant's
// attribute rows against it, so the device side of any join the planner picks (merge, hash or a
// nested loop) reads that tenant's devices only and never visits the heap.
const deviceOwnerProbeIndex = "ix_devices_tenant_owner_probe"

// NewDeviceOwnerProbeIndexSchema adds the owner index of the orphan probes, built concurrently
// because devices is written by every live service. Re-runnable: an index a failed build left
// invalid is dropped and rebuilt, a valid one is kept.
func NewDeviceOwnerProbeIndexSchema() *gormigrate.Migration {
	table := deviceOwnerProbeIndexSnapshot{}.TableName()
	return &gormigrate.Migration{
		ID: "20270116120000",
		Migrate: func(tx *gorm.DB) error {
			if tx.Dialector.Name() != "postgres" {
				return nil
			}
			return buildProbeIndex(tx, deviceOwnerProbeIndex, table, "(tenant_id, id)")
		},
		Rollback: func(tx *gorm.DB) error {
			if tx.Dialector.Name() != "postgres" {
				return nil
			}
			return dropProbeIndex(tx, deviceOwnerProbeIndex)
		},
	}
}
