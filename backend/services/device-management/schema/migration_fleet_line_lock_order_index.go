// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewFleetLineLockOrderIndexSchema())

// NewFleetLineLockOrderIndexSchema adds the index behind every page of one operation's lines
// taken in lock order: `tenant_id = ? AND operation_id = ? ORDER BY id LIMIT n FOR UPDATE`.
// The snapshot planner's cleanup drops an expired 100,000-line copy a thousand lines a page,
// and retention purges a closed operation the same way. The only per-operation indexes are
// keyed on ordinal, settlement or target, so each page read every remaining line of the
// operation and sorted it to keep the first thousand: a 100,000-line cleanup read about five
// million rows over its hundred pages.
//
// Keyed (tenant_id, operation_id, id): the tenant predicate every scoped read adds, the
// operation, then the lock order, so a page reads exactly the entries it locks.
//
// No snapshot struct, by this area's convention for index-only migrations (see
// NewFleetLineTenantAwaitingIndexSchema): the DDL below names every column literally and is
// the frozen snapshot. Re-runnable (IF NOT EXISTS; migrations run with UseTransaction:false
// and replay from the top) and not CONCURRENTLY, for the reason NewListOrderIndexesSchema
// gives: a failed concurrent build leaves an INVALID index the replay would then skip. The
// plain build holds the table's write lock while it runs; bulk changes are a Preview, and the
// retained lines a tier allows keep the build to seconds.
func NewFleetLineLockOrderIndexSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270312120000",
		Migrate: func(tx *gorm.DB) error {
			return tx.Exec(`CREATE INDEX IF NOT EXISTS ix_fleet_operation_lines_lock_order ` +
				`ON "device-management".fleet_operation_lines (tenant_id, operation_id, id);`).Error
		},
		// Dropping it changes no row and no answer; the paged reads just sort again.
		Rollback: func(tx *gorm.DB) error {
			return tx.Exec(`DROP INDEX IF EXISTS "device-management".ix_fleet_operation_lines_lock_order;`).Error
		},
	}
}
