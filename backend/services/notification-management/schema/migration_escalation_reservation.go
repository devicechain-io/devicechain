// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270417000003",
	Migrate: func(db *gorm.DB) error {
		const table = `"notification-management".notification_states`
		// The v1.18 to v2.0 upgrade is a planned pause with every service scaled to zero.
		// Draining the old pools avoids stale prepared SELECT * plans across this ALTER.
		// Literal DDL freezes the nullable column types independently of the live model.
		return rdb.AlterBusyTables(db.Statement.Context, db, rdb.AccessExclusive, []string{table}, func(tx *gorm.DB) error {
			return tx.Exec(`ALTER TABLE ` + table + `
				ADD COLUMN IF NOT EXISTS pending_escalation_tier bigint,
				ADD COLUMN IF NOT EXISTS pending_escalation_lease timestamp with time zone,
				ADD COLUMN IF NOT EXISTS pending_escalation_attempts bigint,
				ADD COLUMN IF NOT EXISTS pending_escalation_owner text`).Error
		})
	},
	Rollback: func(*gorm.DB) error { return nil },
})
