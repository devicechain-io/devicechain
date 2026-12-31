// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewAverageUsage())

// Frozen at creation. Never substitute the live projection.
type averageUsageSchema struct {
	TenantId    string    `gorm:"type:varchar(256);primaryKey;not null"`
	PartitionId string    `gorm:"type:varchar(128);primaryKey;not null"`
	Readings    int       `gorm:"not null"`
	Windows     int       `gorm:"not null"`
	Late        uint64    `gorm:"type:bigint;not null"`
	TooOld      uint64    `gorm:"type:bigint;not null"`
	OverLimit   uint64    `gorm:"type:bigint;not null"`
	NoRoom      uint64    `gorm:"type:bigint;not null"`
	SampledAt   time.Time `gorm:"not null"`
}

func (averageUsageSchema) TableName() string { return "average_usage" }

func NewAverageUsage() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270615000020",
		Migrate: func(tx *gorm.DB) error {
			if tx.Migrator().HasTable(&averageUsageSchema{}) {
				return nil
			}
			return tx.Migrator().CreateTable(&averageUsageSchema{})
		},
		Rollback: func(tx *gorm.DB) error {
			return tx.Migrator().DropTable(&averageUsageSchema{})
		},
	}
}
