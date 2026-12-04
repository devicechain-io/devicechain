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
			// the lock taken by the swap. Lock devices BEFORE renewals: a v1.12 pod's device
			// delete cascades devices -> renewals, so the opposite order deadlocks against it.
			for _, ddl := range []string{
				`DO $$
				BEGIN
					IF NOT EXISTS (SELECT 1 FROM pg_constraint
						WHERE conrelid = '` + table + `'::regclass
						AND conname = 'fk_device_certificate_renewals_device' AND confdeltype = 'n') THEN
						LOCK TABLE "device-management".devices IN SHARE ROW EXCLUSIVE MODE;
						LOCK TABLE ` + table + ` IN ACCESS EXCLUSIVE MODE;
						ALTER TABLE ` + table + ` ALTER COLUMN device_id DROP NOT NULL;
						ALTER TABLE ` + table + ` DROP CONSTRAINT IF EXISTS fk_device_certificate_renewals_device;
						ALTER TABLE ` + table + ` ADD CONSTRAINT fk_device_certificate_renewals_device
							FOREIGN KEY (device_id) REFERENCES "device-management".devices (id) ON DELETE SET NULL NOT VALID;
					END IF;
				END; $$`,
				`ALTER TABLE ` + table + ` VALIDATE CONSTRAINT fk_device_certificate_renewals_device`,
			} {
				if err := tx.Exec(ddl).Error; err != nil {
					return err
				}
			}
			// Concurrent build (migrations run outside a transaction); an INVALID leftover from
			// a failed attempt is dropped and rebuilt by buildProbeIndex.
			return buildProbeIndex(tx, "idx_device_certificate_renewals_retired_fingerprint", table,
				`(tenant_id, predecessor_fingerprint) WHERE retired_at IS NOT NULL`)
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("certificate retirements must survive device deletion")
		},
	}
}
