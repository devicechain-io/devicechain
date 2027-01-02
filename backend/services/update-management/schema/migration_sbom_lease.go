// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270710000500",
	Migrate: func(db *gorm.DB) error {
		type sbomImportAttempt struct {
			LeaseID    string `gorm:"type:text"`
			BodyDigest string `gorm:"type:text"`
		}
		return db.AutoMigrate(&sbomImportAttempt{})
	},
})
