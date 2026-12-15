// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewCatalogRevisionMigration())

// The default covers both existing rows and inserts by pre-upgrade pods.
type tenantRevisionSnapshot struct {
	ID       uint  `gorm:"primaryKey"`
	Revision int64 `gorm:"not null;default:1"`
}

type tierRevisionSnapshot tenantRevisionSnapshot

func (tenantRevisionSnapshot) TableName() string { return "iam_tenants" }
func (tierRevisionSnapshot) TableName() string   { return "iam_tenant_tiers" }

func NewCatalogRevisionMigration() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270311120000",
		Migrate: func(tx *gorm.DB) error {
			return tx.AutoMigrate(&tenantRevisionSnapshot{}, &tierRevisionSnapshot{})
		},
	}
}
