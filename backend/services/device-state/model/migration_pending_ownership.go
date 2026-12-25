// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(newPendingOwnershipSchema())

// pendingOwnershipDDL is the snapshot of the pending_ownerships table as this migration
// creates it: one ownership fact per device incarnation that has not reported yet (PendingOwnership is
// the live model, and never stands in for this). Each statement is re-runnable.
var pendingOwnershipDDL = []string{
	`CREATE TABLE IF NOT EXISTS "device-state".pending_ownerships (
		id bigserial PRIMARY KEY,
		created_at timestamptz,
		updated_at timestamptz,
		tenant_id varchar(128) NOT NULL,
		device_token varchar(128) NOT NULL,
		incarnation bigint NOT NULL,
		scope_anchors text[],
		scope_anchors_at timestamptz NOT NULL
	)`,
	`CREATE UNIQUE INDEX IF NOT EXISTS idx_pending_ownership_tenant_token
		ON "device-state".pending_ownerships (tenant_id, device_token, incarnation)`,
}

// newPendingOwnershipSchema creates the table an ownership fact that precedes a device's
// first report is kept in, so that it never occupies a device_states row: a writer of the
// previous release, running beside this one during a rolling upgrade, inserts a device's
// first row with ON CONFLICT on (tenant_id, device_token) and reads it back through the
// default scope, so a hidden row on that key fails its batch or hides its report.
//
// It is APPENDED; the baseline is frozen. Each statement is re-runnable, and only adds: a pod
// of the previous release never names this table.
func newPendingOwnershipSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270320120000",
		Migrate: func(db *gorm.DB) error {
			for _, stmt := range pendingOwnershipDDL {
				if err := db.Exec(stmt).Error; err != nil {
					return err
				}
			}
			return nil
		},
		Rollback: func(db *gorm.DB) error {
			return db.Exec(`DROP TABLE IF EXISTS "device-state".pending_ownerships`).Error
		},
	}
}
