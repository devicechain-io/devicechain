// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewFirmwareClosureSchema())

// Frozen snapshot: one row per tenant whose firmware updates have ever been closed.
type firmwareClosureSnapshot struct{}

func (firmwareClosureSnapshot) ddl() string {
	return `CREATE TABLE IF NOT EXISTS "update-management".control_firmware_closures (
 tenant_id varchar(128) PRIMARY KEY CHECK (length(btrim(tenant_id)) > 0),
 state text NOT NULL CHECK (state IN ('OPEN','CLOSED')),
 withdrawn boolean NOT NULL,
 generation bigint NOT NULL CHECK (generation > 0),
 placement_group bigint NOT NULL CHECK (placement_group >= 0),
 placement_epoch bigint NOT NULL CHECK (placement_epoch >= 0),
 erasure_epoch bigint NOT NULL CHECK (erasure_epoch >= 0),
 closed_at timestamptz NOT NULL,
 reopened_at timestamptz,
 actor varchar(256) NOT NULL,
 reason varchar(1024) NOT NULL
)`
}

// NewFirmwareClosureSchema adds the tenant's firmware closure record. It is additive.
func NewFirmwareClosureSchema() *gormigrate.Migration {
	return &gormigrate.Migration{ID: "20270420000205", Migrate: func(db *gorm.DB) error {
		// SQLite fixtures run this chain but never close a tenant.
		if db.Dialector.Name() == "sqlite" {
			return nil
		}
		return db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec("SET LOCAL lock_timeout = '500ms'").Error; err != nil {
				return err
			}
			return tx.Exec(firmwareClosureSnapshot{}.ddl()).Error
		})
	}}
}
