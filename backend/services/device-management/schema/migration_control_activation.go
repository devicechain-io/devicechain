// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"errors"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewControlActivationSchema())

// Staging is independent of the active projection. The existing SHADOW
// and NULL-only constraints and disabled trigger stay in place. Old policy
// refreshes can advance revision without modifying a prepared stamp.
type controlActivationSnapshot struct {
	PreparedEpoch    *int64
	PreparedRevision *int64 `gorm:"type:bigint CONSTRAINT control_prepared_stamp CHECK ((prepared_epoch IS NULL AND prepared_revision IS NULL) OR (prepared_epoch IS NOT NULL AND prepared_revision IS NOT NULL AND prepared_epoch > 0 AND prepared_revision > 0))"`
}

func (controlActivationSnapshot) TableName() string { return "control_admission_policies" }

func NewControlActivationSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270219000002",
		Migrate: func(tx *gorm.DB) error {
			m := tx.Migrator()
			snapshot := &controlActivationSnapshot{}
			// Add the pair check with its second column, without a table
			// rebuild or a separate, interruptible constraint installation.
			for _, column := range []string{"PreparedEpoch", "PreparedRevision"} {
				if !m.HasColumn(snapshot, column) {
					if err := m.AddColumn(snapshot, column); err != nil {
						return err
					}
				}
			}
			return nil
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("prepared control stamps survive binary rollback")
		},
	}
}
