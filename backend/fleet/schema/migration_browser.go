// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270407000001",
	Migrate: func(tx *gorm.DB) error {
		type providerBrowserState struct {
			FlowID     string    `gorm:"type:text;primaryKey"`
			TenantID   *string   `gorm:"type:varchar;check:browser_instance_v1,tenant_id IS NULL"`
			IssuerKind string    `gorm:"type:text;not null"`
			Subject    *string   `gorm:"type:text"`
			ExpiresAt  time.Time `gorm:"not null"`
			RetainTill time.Time `gorm:"not null"`
			EndedAt    *time.Time
		}
		snapshot := &providerBrowserState{}
		if tx.Migrator().HasTable(snapshot) {
			return nil
		}
		return tx.Migrator().CreateTable(snapshot)
	},
})
