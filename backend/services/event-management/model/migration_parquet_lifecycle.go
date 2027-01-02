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

// Old capture writers omit delivery. Refuse delivery until enrollment pins a job.
type parquetLifecycleSnapshot struct {
	Generation int64  `gorm:"not null;default:0"`
	Delivery   string `gorm:"not null;default:CLOSED"`
}

func (parquetLifecycleSnapshot) TableName(n schema.Namer) string {
	return n.TableName("parquet_exports")
}

func NewParquetLifecycleSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270622000406",
		Migrate: func(db *gorm.DB) error {
			shape := &parquetLifecycleSnapshot{}
			if db.Dialector.Name() != "postgres" {
				for _, col := range []string{"generation", "delivery"} {
					if !db.Migrator().HasColumn(shape, col) {
						if err := db.Migrator().AddColumn(shape, col); err != nil {
							return err
						}
					}
				}
				return nil
			}
			const table = `"event-management".parquet_exports`
			ctx, cancel := context.WithTimeout(db.Statement.Context, time.Minute)
			defer cancel()
			return rdb.AlterBusyTables(ctx, db, rdb.AccessExclusive, []string{table}, func(tx *gorm.DB) error {
				return tx.Exec("ALTER TABLE " + table + `
					ADD COLUMN IF NOT EXISTS generation bigint NOT NULL DEFAULT 0,
					ADD COLUMN IF NOT EXISTS delivery text NOT NULL DEFAULT 'CLOSED'`).Error
			})
		},
	}
}

var _ = MigrationChain.Register(NewParquetLifecycleSchema())
