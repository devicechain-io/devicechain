// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// NewAttributeDeletedEntityIndexSchema adds the index the orphaned-attribute probe needs for the
// soft-deleted half of its rows: one tenant's soft-deleted attribute rows for an entity type, in
// entity order.
//
// The probe (CountOrphanedDeviceAttributes, HasOrphanedDeviceAttributes, and the intent seam's
// readiness answer through the latter) asks, for the caller's tenant, which device attribute rows
// name a device that no longer exists, soft-deleted rows included, because they remain physical
// rows until the orphan sweep deletes them. Every attribute index that leads with the tenant is
// partial on deleted_at IS NULL, so asked as one statement over both halves the probe walked
// idx_entity_attr_key, which leads with entity_type and carries no tenant, and fetched each heap
// row to read its tenant. Its cost grew with the whole instance, not with the tenant asking: on two
// 500,000-device tenants (8.7 million attribute rows in the instance) a quiet probe took 4.9 s,
// and under load it outlasted its 5 s bound.
//
// The probe now asks the two halves separately (orphanAttributeHalves). The live half is an
// index-only scan of uix_entity_attributes_key, which already leads with (tenant_id, entity_type,
// entity_id). This index serves the soft-deleted half the same way, and holds only soft-deleted
// rows, so it is as small as the tombstones are few, and no read of live rows can choose it. A
// full (non-partial) index on the same columns was tried first and was the wrong shape: the
// observation's per-member attribute lookup preferred it to uix_entity_attributes_key and read
// every attribute of each member instead of one.
//
// 🔴 NO SNAPSHOT STRUCT, by this area's convention for index-only migrations (see
// NewListOrderIndexesSchema and NewFleetLineUnsettledIndexSchema): the DDL below names every
// column literally and IS the snapshot. Re-runnable (IF NOT EXISTS; migrations run with
// UseTransaction:false and replay from the top) and not CONCURRENTLY, for the reason
// NewListOrderIndexesSchema gives: a failed concurrent build leaves an INVALID index that the
// replay's IF NOT EXISTS then skips forever. The plain build holds entity_attributes' write lock
// (reads continue) while it reads the table once and writes only the soft-deleted rows.
//
// It changes no result: an index adds an access path and nothing else.
func NewAttributeDeletedEntityIndexSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270105120000",
		Migrate: func(tx *gorm.DB) error {
			return tx.Exec(`CREATE INDEX IF NOT EXISTS ix_entity_attributes_deleted_entity ` +
				`ON "device-management".entity_attributes (tenant_id, entity_type, entity_id) ` +
				`WHERE deleted_at IS NOT NULL;`).Error
		},
		// Dropping it leaves every row in place and every read answering the same; the probe's
		// soft-deleted half just reads the tenant's rows from the heap again. Re-runnable in this
		// direction too.
		Rollback: func(tx *gorm.DB) error {
			return tx.Exec(`DROP INDEX IF EXISTS "device-management".ix_entity_attributes_deleted_entity;`).Error
		},
	}
}
