// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

// Frozen shapes. The leading varchar tenant keys also register both tables
// for direct deletion by the catalog-based purge, including older pods.
type parquetExportSnapshot struct {
	TenantId      string    `gorm:"primaryKey;type:varchar(128)"`
	Token         string    `gorm:"not null"`
	Enabled       bool      `gorm:"not null"`
	CoverageStart time.Time `gorm:"not null"`
	Revision      int64     `gorm:"not null"`
	Incarnation   time.Time `gorm:"not null"`
}

type parquetMarkerSnapshot struct {
	TenantId string    `gorm:"primaryKey;type:varchar(128)"`
	ExportID string    `gorm:"primaryKey"`
	BatchID  int64     `gorm:"primaryKey;autoIncrement:false"`
	Earliest time.Time `gorm:"not null"`
	Latest   time.Time `gorm:"not null"`
	Count    int64     `gorm:"not null;check:parquet_markers_positive,count > 0"`
}

func (parquetExportSnapshot) TableName(n schema.Namer) string { return n.TableName("parquet_exports") }
func (parquetMarkerSnapshot) TableName(n schema.Namer) string { return n.TableName("parquet_markers") }

func createParquetTables(db *gorm.DB) error {
	return createMissingTables(db, &parquetExportSnapshot{}, &parquetMarkerSnapshot{})
}

func createMissingTables(db *gorm.DB, shapes ...any) error {
	for _, shape := range shapes {
		if !db.Migrator().HasTable(shape) {
			if err := db.Migrator().CreateTable(shape); err != nil {
				return err
			}
		}
	}
	return nil
}

// Old writers omit batch_id. Without a default even compressed history
// reads NULL after restore. Neither rollup projects or groups on this tag.
func NewParquetSchema() *gormigrate.Migration {
	const table = `"event-management"."measurement_events"`
	return &gormigrate.Migration{
		ID: "20270622000401",
		Migrate: func(db *gorm.DB) error {
			ctx, cancel := context.WithTimeout(db.Statement.Context, time.Minute)
			defer cancel()
			if err := createParquetTables(db.WithContext(ctx)); err != nil {
				return err
			}
			if err := db.WithContext(ctx).Exec(`CREATE SEQUENCE IF NOT EXISTS "event-management".export_batch_seq
				OWNED BY "event-management".parquet_markers.batch_id`).Error; err != nil {
				return err
			}
			return rdb.AlterBusyTables(ctx, db, rdb.AccessExclusive, []string{table}, func(tx *gorm.DB) error {
				return tx.Exec(`ALTER TABLE ` + table + ` ADD COLUMN IF NOT EXISTS batch_id bigint`).Error
			})
		},
	}
}

var _ = MigrationChain.Register(NewParquetSchema())
