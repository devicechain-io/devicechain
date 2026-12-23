// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

type otaReceiptSigner struct {
	SignerToken string `gorm:"size:128;not null;default:''"`
}

func (otaReceiptSigner) TableName() string { return "ota_assignment_receipts" }

var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270420000002",
	Migrate: func(db *gorm.DB) error {
		row := &otaReceiptSigner{}
		if db.Migrator().HasColumn(row, "SignerToken") {
			return nil
		}
		return db.Migrator().AddColumn(row, "SignerToken")
	},
})
