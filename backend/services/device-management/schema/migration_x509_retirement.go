// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"errors"
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewX509RetirementSchema())

// Snapshot of the renewal table columns touched by the retirement migration.
type certificateRetirementSnapshot struct {
	TenantId               string
	DeviceId               *uint
	PredecessorFingerprint string
	RetiredAt              *time.Time
}

func (certificateRetirementSnapshot) TableName() string { return "device_certificate_renewals" }

// NewX509RetirementSchema detaches renewal rows from deleted devices so that their
// retirements stay enforceable. Existing writers still insert the same device ID.
func NewX509RetirementSchema() *gormigrate.Migration {
	table := `"device-management".` + (certificateRetirementSnapshot{}).TableName()
	return &gormigrate.Migration{
		ID: "20270116000000",
		Migrate: func(tx *gorm.DB) error {
			// Swap the foreign key atomically. Validate separately to avoid scanning under
			// the lock taken by the swap.
			for _, ddl := range []string{
				`DO $$
				BEGIN
					IF NOT EXISTS (SELECT 1 FROM pg_constraint
						WHERE conrelid = '` + table + `'::regclass
						AND conname = 'fk_device_certificate_renewals_device' AND confdeltype = 'n') THEN
						ALTER TABLE ` + table + ` ALTER COLUMN device_id DROP NOT NULL;
						ALTER TABLE ` + table + ` DROP CONSTRAINT IF EXISTS fk_device_certificate_renewals_device;
						ALTER TABLE ` + table + ` ADD CONSTRAINT fk_device_certificate_renewals_device
							FOREIGN KEY (device_id) REFERENCES "device-management".devices (id) ON DELETE SET NULL NOT VALID;
					END IF;
				END; $$`,
				`ALTER TABLE ` + table + ` VALIDATE CONSTRAINT fk_device_certificate_renewals_device`,
				`CREATE INDEX IF NOT EXISTS idx_device_certificate_renewals_retired_fingerprint
					ON ` + table + ` (tenant_id, predecessor_fingerprint) WHERE retired_at IS NOT NULL`,
			} {
				if err := tx.Exec(ddl).Error; err != nil {
					return err
				}
			}
			return nil
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("certificate retirements must survive device deletion")
		},
	}
}
