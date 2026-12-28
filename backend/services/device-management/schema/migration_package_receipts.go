// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewPackageReceiptsSchema())

type packageReceipt struct {
	ID            uint      `gorm:"primarykey"`
	CreatedAt     time.Time `gorm:"not null"`
	TenantId      string    `gorm:"size:128;not null;uniqueIndex:uix_package_receipts_request,priority:1"`
	RequestId     string    `gorm:"size:128;not null;uniqueIndex:uix_package_receipts_request,priority:2"`
	Actor         string    `gorm:"size:320;not null"`
	PackageDigest string    `gorm:"size:80;not null"`
	PlanDigest    string    `gorm:"size:80;not null"`
	ProfileId     uint      `gorm:"not null"`
	ActivationId  uint      `gorm:"not null"`
	RuleId        uint      `gorm:"not null"`
	EntityToken   string    `gorm:"size:128;not null"`
	DraftDigest   string    `gorm:"size:80;not null"`
}

// NewPackageReceiptsSchema keeps the original outcome even after draft deletion.
func NewPackageReceiptsSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID:      "20270615000002",
		Migrate: func(tx *gorm.DB) error { return tx.AutoMigrate(&packageReceipt{}) },
		Rollback: func(tx *gorm.DB) error {
			return dropTables(tx, []string{"package_receipts"})
		},
	}
}
