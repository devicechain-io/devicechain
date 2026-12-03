// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"errors"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// NewAttributeValueDigestIndexSchema expands the facet access paths without
// indexing the raw value again. An incompressible value reaches a btree entry's
// limit at about 2.7 KB although the writer accepts 64 KiB. md5(value)::uuid is
// always 16 bytes; selector equality also compares values so collisions cannot
// change membership.
//
// Keep ix_entity_attributes_facet_value this release: v1.10/v1.11 pods emit the
// bare value equality during rolling upgrades. A later minor must append its
// drop (the contract step), which lifts the old index's large-value refusal.
//
// These literal DDL statements ARE this index-only migration's own snapshot;
// no live models or AutoMigrate participate. IF NOT EXISTS allows replay after
// partial failure with UseTransaction:false. Like the other index migrations,
// the build is not concurrent; attribute writes pause while the index builds.
//
// Equality states one fact twice. Without dependency statistics the planner
// multiplies digest and value selectivities, underestimates dense targets and
// exceeds the intent seam's rows-examined budget. A partial expression index
// supplies no expression statistics itself. ANALYZE populates the statistics
// immediately, including when upgrading an otherwise settled table.
func NewAttributeValueDigestIndexSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270110120000",
		Migrate: func(tx *gorm.DB) error {
			if tx.Dialector.Name() != "postgres" {
				return nil
			}
			for _, stmt := range []string{
				`CREATE INDEX IF NOT EXISTS ix_entity_attributes_facet_digest ` +
					`ON "device-management".entity_attributes (tenant_id, entity_type, scope, attr_key, (md5(value)::uuid), entity_id) ` +
					`WHERE deleted_at IS NULL;`,
				`CREATE STATISTICS IF NOT EXISTS "device-management".st_entity_attributes_value_digest (dependencies) ` +
					`ON value, (md5(value)::uuid) FROM "device-management".entity_attributes;`,
				`ANALYZE "device-management".entity_attributes;`,
			} {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("the attribute digest access path cannot be rolled back during a rolling upgrade")
		},
	}
}
