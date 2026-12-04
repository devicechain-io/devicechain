// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"database/sql"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewBoundedProbeIndexesSchema())

// These snapshots describe only the columns used by the index definitions.
type orphanProbeIndexSnapshot struct {
	TenantId   string
	DeletedAt  gorm.DeletedAt
	EntityId   uint
	EntityType string
}

func (orphanProbeIndexSnapshot) TableName() string {
	return `"device-management".entity_attributes`
}

type fleetProbeIndexSnapshot struct {
	ID            uint
	TenantId      string
	OperationId   uint
	Ordinal       int32
	Posting       string
	NextAttemptAt sql.NullTime
}

func (fleetProbeIndexSnapshot) TableName() string {
	return `"device-management".fleet_operation_lines`
}

type probeIndex struct {
	name, table, definition string
}

func boundedProbeIndexes() []probeIndex {
	attributes := orphanProbeIndexSnapshot{}.TableName()
	lines := fleetProbeIndexSnapshot{}.TableName()
	// Separate the live and tombstone predicates so the indexes can store
	// only the tenant and device IDs and deduplicate repeated attribute keys.
	// The bytewise device discriminator is specific to the orphan queries.
	// The digest's ordinary equality leaves its scope/key indexes eligible.
	const device = `(tenant_id, entity_id) WHERE entity_type COLLATE "C" = 'device' AND `
	return []probeIndex{
		{"ix_entity_attributes_device_orphan_probe", attributes, device + `deleted_at IS NULL`},
		{"ix_entity_attributes_device_orphan_tombstone_probe", attributes, device + `deleted_at IS NOT NULL`},
		{"ix_fleet_operation_lines_tenant_planned", lines, `(tenant_id) WHERE posting = 'PLANNED'`},
		{"ix_fleet_operation_lines_due_first", lines, `(tenant_id, operation_id, ordinal) INCLUDE (id) WHERE posting = 'PLANNED' AND next_attempt_at IS NULL`},
		{"ix_fleet_operation_lines_due_retry", lines, `(tenant_id, operation_id, next_attempt_at) INCLUDE (id, ordinal) WHERE posting = 'PLANNED' AND next_attempt_at IS NOT NULL`},
	}
}

// NewBoundedProbeIndexesSchema adds covering access paths for the device
// orphan probe, planned-line admission count and driver batches.
func NewBoundedProbeIndexesSchema() *gormigrate.Migration {
	indexes := boundedProbeIndexes()
	return &gormigrate.Migration{
		ID: "20270114164115",
		Migrate: func(tx *gorm.DB) error {
			if tx.Dialector.Name() != "postgres" {
				return nil
			}
			for _, index := range indexes {
				if err := buildProbeIndex(tx, index.name, index.table, index.definition); err != nil {
					return err
				}
			}
			return nil
		},
		Rollback: func(tx *gorm.DB) error {
			if tx.Dialector.Name() != "postgres" {
				return nil
			}
			for _, index := range indexes {
				if err := dropProbeIndex(tx, index.name); err != nil {
					return err
				}
			}
			return nil
		},
	}
}

func dropProbeIndex(tx *gorm.DB, name string) error {
	return tx.Exec(`DROP INDEX CONCURRENTLY IF EXISTS "device-management".` + name).Error
}

func buildProbeIndex(tx *gorm.DB, name, table, definition string) error {
	// A failed concurrent build can leave an invalid index behind, which
	// IF NOT EXISTS would skip. The migration chain serializes attempts.
	var valid sql.NullBool
	if err := tx.Raw(`SELECT i.indisvalid FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
 JOIN pg_namespace n ON n.oid = c.relnamespace
 WHERE n.nspname = 'device-management' AND c.relname = ?`, name).Scan(&valid).Error; err != nil {
		return err
	}
	if valid.Valid && !valid.Bool {
		if err := dropProbeIndex(tx, name); err != nil {
			return err
		}
	}
	return tx.Exec("CREATE INDEX CONCURRENTLY IF NOT EXISTS " + name + " ON " + table + " " + definition).Error
}
