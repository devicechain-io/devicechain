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

type tenantPlannedIndexSnapshot struct {
	TenantId string
	Posting  string
}

func (tenantPlannedIndexSnapshot) TableName() string {
	return `"device-management".fleet_operation_lines`
}

// NewBoundedProbeIndexesSchema adds covering access paths for the device
// attribute probe and the tenant-scoped planned-line admission count.
func NewBoundedProbeIndexesSchema() *gormigrate.Migration {
	const orphan = "ix_entity_attributes_device_orphan_probe"
	const planned = "ix_fleet_operation_lines_tenant_planned"
	return &gormigrate.Migration{
		ID: "20270114164115",
		Migrate: func(tx *gorm.DB) error {
			if tx.Dialector.Name() != "postgres" {
				return nil
			}
			if err := buildProbeIndex(tx, orphan, orphanProbeIndexSnapshot{}.TableName(),
				`(tenant_id, deleted_at, entity_id) INCLUDE (entity_type) WHERE entity_type = 'device'`); err != nil {
				return err
			}
			return buildProbeIndex(tx, planned, tenantPlannedIndexSnapshot{}.TableName(),
				`(tenant_id) WHERE posting = 'PLANNED'`)
		},
		Rollback: func(tx *gorm.DB) error {
			if tx.Dialector.Name() != "postgres" {
				return nil
			}
			for _, index := range []string{planned, orphan} {
				if err := dropProbeIndex(tx, index); err != nil {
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
