// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/schema"
)

type parquetReceiptSnapshot struct {
	TenantId          string `gorm:"type:varchar(128)"`
	Day               time.Time
	LastOccurredTime  time.Time
	FirstOccurredTime time.Time
}

func (parquetReceiptSnapshot) TableName(n schema.Namer) string { return n.TableName("parquet_parts") }

func NewParquetReceiptsSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270622000407",
		Migrate: func(db *gorm.DB) error {
			table := clause.Table{Name: parquetReceiptSnapshot{}.TableName(db.NamingStrategy)}
			add := func(tx *gorm.DB) error {
				return tx.Exec(`CREATE INDEX IF NOT EXISTS idx_parquet_parts_receipts
					ON ? (tenant_id, day, last_occurred_time, first_occurred_time)
					WHERE kind = 'DATA' AND state = 'VERIFIED'`, table).Error
			}
			if db.Dialector.Name() != "postgres" {
				return add(db)
			}
			ctx, cancel := context.WithTimeout(db.Statement.Context, time.Minute)
			defer cancel()
			return rdb.AlterBusyTable(ctx, db, `"event-management".parquet_parts`, add)
		},
	}
}

var _ = MigrationChain.Register(NewParquetReceiptsSchema())
