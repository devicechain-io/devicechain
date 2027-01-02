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

type parquetReplaySnapshot struct {
	TenantId string `gorm:"type:varchar(128)"`
	Replay   []byte
}

func (parquetReplaySnapshot) TableName(n schema.Namer) string { return n.TableName("parquet_runs") }

func NewParquetReplaySchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270622000408",
		Migrate: func(db *gorm.DB) error {
			shape := &parquetReplaySnapshot{}
			if db.Dialector.Name() != "postgres" {
				if db.Migrator().HasColumn(shape, "Replay") {
					return nil
				}
				return db.Migrator().AddColumn(shape, "Replay")
			}
			ctx, cancel := context.WithTimeout(db.Statement.Context, time.Minute)
			defer cancel()
			const table = `"event-management".parquet_runs`
			return rdb.AlterBusyTables(ctx, db, rdb.AccessExclusive, []string{table}, func(tx *gorm.DB) error {
				return tx.Exec("ALTER TABLE " + table + " ADD COLUMN IF NOT EXISTS replay bytea").Error
			})
		},
	}
}

var _ = MigrationChain.Register(NewParquetReplaySchema())
