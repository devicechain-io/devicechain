// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewBuildingPictureDeletionsSchema())

// A picture cannot outlive its building FK. Keep its exact upload identity
// separately until the object store acknowledges deletion.
type buildingPictureDeletion struct {
	TenantId   string `gorm:"primaryKey;not null;size:128"`
	PictureId  uint   `gorm:"primaryKey;not null;autoIncrement:false"`
	Token      string `gorm:"not null;size:128"`
	SHA256     string `gorm:"not null;column:sha256;type:char(64)"`
	ObjectRef  string `gorm:"not null;type:text"`
	SizeBytes  int32  `gorm:"not null"`
	LeaseUntil *time.Time
}

func NewBuildingPictureDeletionsSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270701000002",
		Migrate: func(tx *gorm.DB) error {
			if tx.Migrator().HasTable(&buildingPictureDeletion{}) {
				return nil
			}
			return tx.Migrator().CreateTable(&buildingPictureDeletion{})
		},
		Rollback: func(tx *gorm.DB) error {
			return dropTables(tx, []string{"building_picture_deletions"})
		},
	}
}
