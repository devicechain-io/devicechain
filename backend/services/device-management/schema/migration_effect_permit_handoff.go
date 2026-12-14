// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"errors"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewEffectPermitHandoffSchema())

func NewEffectPermitHandoffSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270215000000",
		Migrate: func(tx *gorm.DB) error {
			if tx.Dialector.Name() != "postgres" {
				return nil
			}
			for _, statement := range []string{effectPermitHandoffColumn, effectPermitHandoffRefColumn} {
				if err := tx.Exec(statement).Error; err != nil {
					return err
				}
			}
			return nil
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("effect permit handoff claims cannot be rolled back")
		},
	}
}

// This DDL is the migration snapshot. Old writers can omit the column. An
// exposed receipt with the default has unknown handoff status and stays blocked.
const effectPermitHandoffColumn = `ALTER TABLE "device-management".effect_permits
    ADD COLUMN IF NOT EXISTS handoff_state text NOT NULL DEFAULT ''`

// The attempt reference a handoff claim mints. A device result must echo it to
// release the receipt; an empty reference releases nothing.
const effectPermitHandoffRefColumn = `ALTER TABLE "device-management".effect_permits
    ADD COLUMN IF NOT EXISTS handoff_ref text NOT NULL DEFAULT ''`
