// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"errors"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewX509RenewalSchema())

// NewX509RenewalSchema is an additive snapshot. Credential IDs are recorded as values so
// deleting an old pin or resetting a device's provisioning keeps the history readable.
// The device FK also removes history when an older pod deletes the device.
func NewX509RenewalSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270111090000",
		Migrate: func(tx *gorm.DB) error {
			for _, ddl := range []string{
				`ALTER TABLE "device-management".provisioning_profiles
					ADD COLUMN IF NOT EXISTS x509_renewal_enabled boolean NOT NULL DEFAULT false,
					ADD COLUMN IF NOT EXISTS x509_renewal_grace_seconds integer NOT NULL DEFAULT 0,
					ADD COLUMN IF NOT EXISTS x509_retire_on_first_use boolean NOT NULL DEFAULT false`,
				`ALTER TABLE "device-management".device_credentials
					ADD COLUMN IF NOT EXISTS certificate_renewal_pending boolean NOT NULL DEFAULT false`,
				`CREATE TABLE IF NOT EXISTS "device-management".device_past_revoked_serials (
					tenant_id varchar(128) NOT NULL,
					trust_anchor_id bigint NOT NULL,
					issuer_key varchar(64) NOT NULL,
					issuer_name varchar(64) NOT NULL,
					serial varchar(64) NOT NULL,
					PRIMARY KEY (tenant_id, trust_anchor_id, issuer_key, issuer_name, serial),
					CONSTRAINT fk_device_past_revoked_serials_anchor FOREIGN KEY (trust_anchor_id)
						REFERENCES "device-management".device_trust_anchors (id) ON DELETE CASCADE
				)`,
				`CREATE INDEX IF NOT EXISTS idx_device_past_revoked_serials_anchor
					ON "device-management".device_past_revoked_serials (trust_anchor_id)`,
				`CREATE TABLE IF NOT EXISTS "device-management".device_certificate_renewals (
					id bigint PRIMARY KEY,
					tenant_id varchar(128) NOT NULL,
					device_id bigint NOT NULL,
					predecessor_credential_id bigint NOT NULL,
					predecessor_token varchar(128) NOT NULL,
					replacement_token varchar(128) NOT NULL,
					predecessor_fingerprint varchar(64) NOT NULL,
					replacement_fingerprint varchar(64) NOT NULL,
					predecessor_expires_at timestamptz NOT NULL,
					trust_anchor_id bigint NOT NULL,
					predecessor_issuer_key varchar(64) NOT NULL,
					predecessor_issuer_name varchar(64) NOT NULL,
					predecessor_serial varchar(64) NOT NULL,
					created_at timestamptz NOT NULL,
					retire_on_first_use boolean NOT NULL,
					first_used_at timestamptz,
					retired_at timestamptz,
					superseded_at timestamptz,
					CONSTRAINT fk_device_certificate_renewals_device FOREIGN KEY (device_id)
						REFERENCES "device-management".devices (id) ON DELETE CASCADE
				)`,
				`CREATE INDEX IF NOT EXISTS idx_device_certificate_renewals_device
					ON "device-management".device_certificate_renewals (device_id, tenant_id, id DESC)`,
				`CREATE INDEX IF NOT EXISTS idx_device_certificate_renewals_predecessor
					ON "device-management".device_certificate_renewals (predecessor_credential_id)`,
				`CREATE INDEX IF NOT EXISTS idx_device_certificate_renewals_fingerprint
					ON "device-management".device_certificate_renewals (tenant_id, trust_anchor_id, predecessor_fingerprint)`,
				`CREATE INDEX IF NOT EXISTS idx_device_certificate_renewals_serial
					ON "device-management".device_certificate_renewals (tenant_id, trust_anchor_id, predecessor_issuer_key, predecessor_issuer_name, predecessor_serial)`,
				`CREATE TABLE IF NOT EXISTS "device-management".pending_certificate_retirement_kicks (
					tenant_id varchar(128) NOT NULL,
					device_token varchar(255) NOT NULL,
					origin bigint NOT NULL,
					generation bigint NOT NULL,
					requested_at timestamptz NOT NULL,
					not_before timestamptz,
					PRIMARY KEY (tenant_id, device_token, origin)
				)`,
			} {
				if err := tx.Exec(ddl).Error; err != nil {
					return err
				}
			}
			return nil
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("certificate renewal state cannot be rolled back during a rolling upgrade")
		},
	}
}
