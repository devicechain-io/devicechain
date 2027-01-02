// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270710000600",
	Migrate: func(db *gorm.DB) error {
		type sbomFindingPage struct {
			TenantId   string `gorm:"primaryKey;size:128;not null"`
			ArtifactID uint   `gorm:"primaryKey;autoIncrement:false;not null"`
			Number     int32  `gorm:"primaryKey;autoIncrement:false;not null"`
			Snapshot   string `gorm:"not null;size:192"`
			Exact      int32  `gorm:"not null"`
			Possible   int32  `gorm:"not null"`
			Items      string `gorm:"type:text;not null"`
		}
		return db.AutoMigrate(&sbomFindingPage{})
	},
})
