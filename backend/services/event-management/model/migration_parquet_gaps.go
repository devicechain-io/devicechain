// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

// Frozen at 20270622000405. Tenant first for direct, indexed purge.
type parquetGapSnapshot struct {
	TenantId         string    `gorm:"primaryKey;type:varchar(128)"`
	RunID            string    `gorm:"primaryKey"`
	BatchID          int64     `gorm:"primaryKey;autoIncrement:false"`
	Earliest         time.Time `gorm:"not null"`
	Latest           time.Time `gorm:"not null"`
	Expected         int64     `gorm:"not null"`
	NewRows          int64     `gorm:"not null"`
	AlreadyPublished int64     `gorm:"not null"`
	Missing          int64     `gorm:"not null"`
	Reason           string    `gorm:"not null;check:parquet_gaps_reason,reason = 'SOURCE_MISSING'"`
}

func (parquetGapSnapshot) TableName(n schema.Namer) string { return n.TableName("parquet_gaps") }

func NewParquetGapsSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270622000405",
		Migrate: func(db *gorm.DB) error {
			return createMissingTables(db, &parquetGapSnapshot{})
		},
	}
}

var _ = MigrationChain.Register(NewParquetGapsSchema())
