// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewX509KeyChangeSchema())

// NewX509KeyChangeSchema adds the switch that lets a certificate renewal bring a new key, and
// the mark a renewal that did so carries. Both default to false, so a pod of the previous
// release keeps inserting profiles and renewals without naming them.
func NewX509KeyChangeSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270601000021",
		Migrate: func(tx *gorm.DB) error {
			for _, ddl := range []string{
				`ALTER TABLE "device-management".provisioning_profiles
					ADD COLUMN IF NOT EXISTS x509_renewal_key_change boolean NOT NULL DEFAULT false`,
				`ALTER TABLE "device-management".device_certificate_renewals
					ADD COLUMN IF NOT EXISTS key_changed boolean NOT NULL DEFAULT false`,
			} {
				if err := tx.Exec(ddl).Error; err != nil {
					return err
				}
			}
			return nil
		},
	}
}
