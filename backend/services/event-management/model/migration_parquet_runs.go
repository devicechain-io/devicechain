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

// Frozen at 20270622000402. Keep tenant_id first for direct tenant erasure.
type parquetJobSnapshot struct {
	TenantId      string    `gorm:"primaryKey;type:varchar(128)"`
	Incarnation   time.Time `gorm:"not null"`
	ExportID      string    `gorm:"not null"`
	Revision      int64     `gorm:"not null"`
	DestinationID string    `gorm:"not null"`
	Schedule      string    `gorm:"not null;check:parquet_jobs_schedule,schedule IN ('HOURLY','DAILY')"`
	NextCycle     time.Time `gorm:"not null"`
	LastTurn      *time.Time
}

type parquetRunSnapshot struct {
	TenantId      string    `gorm:"primaryKey;type:varchar(128)"`
	RunID         string    `gorm:"primaryKey"`
	Incarnation   time.Time `gorm:"not null"`
	ExportID      string    `gorm:"not null"`
	Revision      int64     `gorm:"not null"`
	DestinationID string    `gorm:"not null"`
	Cycle         time.Time `gorm:"not null"`
	Part          int       `gorm:"not null"`
	State         string    `gorm:"not null;check:parquet_runs_state,state IN ('ACTIVE','HOLD','PUBLISHED')"`
	LeaseOwner    string    `gorm:"not null"`
	Epoch         int64     `gorm:"not null"`
	LeaseUntil    time.Time `gorm:"not null"`
	NextRetry     *time.Time
	ErrorClass    string    `gorm:"type:varchar(64);not null"`
	CreatedAt     time.Time `gorm:"not null"`
	FinishedAt    *time.Time
}

type parquetRunMarkerSnapshot struct {
	TenantId string `gorm:"primaryKey;type:varchar(128)"`
	ExportID string `gorm:"primaryKey"`
	BatchID  int64  `gorm:"primaryKey;autoIncrement:false"`
	RunID    string `gorm:"not null"`
}

func (parquetJobSnapshot) TableName(n schema.Namer) string { return n.TableName("parquet_jobs") }
func (parquetRunSnapshot) TableName(n schema.Namer) string { return n.TableName("parquet_runs") }
func (parquetRunMarkerSnapshot) TableName(n schema.Namer) string {
	return n.TableName("parquet_run_markers")
}

func NewParquetRunsSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270622000402",
		Migrate: func(db *gorm.DB) error {
			if err := createMissingTables(db, &parquetJobSnapshot{}, &parquetRunSnapshot{}, &parquetRunMarkerSnapshot{}); err != nil {
				return err
			}

			// Capture omits assigned. NULL is the pending projection of absent
			// membership, maintained in the assignment transaction.
			if db.Dialector.Name() == "postgres" {
				const markers = `"event-management".parquet_markers`
				ctx, cancel := context.WithTimeout(db.Statement.Context, time.Minute)
				defer cancel()
				if err := rdb.AlterBusyTables(ctx, db, rdb.AccessExclusive, []string{markers}, func(tx *gorm.DB) error {
					return tx.Exec("ALTER TABLE " + markers + " ADD COLUMN IF NOT EXISTS assigned boolean").Error
				}); err != nil {
					return err
				}
			} else if !db.Migrator().HasColumn("parquet_markers", "assigned") {
				if err := db.Exec("ALTER TABLE parquet_markers ADD COLUMN assigned boolean").Error; err != nil {
					return err
				}
			}
			if err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_parquet_markers_pending
				ON ? (tenant_id, export_id, batch_id) WHERE assigned IS NULL`,
				clause.Table{Name: db.NamingStrategy.TableName("parquet_markers")}).Error; err != nil {
				return err
			}
			// Replay indexes independently if startup stopped after CREATE TABLE.
			runs := clause.Table{Name: db.NamingStrategy.TableName("parquet_runs")}
			if err := db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS uix_parquet_runs_active
				ON ? (tenant_id) WHERE state <> 'PUBLISHED'`, runs).Error; err != nil {
				return err
			}
			if err := db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS uix_parquet_runs_cycle
				ON ? (tenant_id, export_id, cycle, part)`, runs).Error; err != nil {
				return err
			}
			return db.Exec(`CREATE INDEX IF NOT EXISTS idx_parquet_run_markers_run
				ON ? (tenant_id, run_id)`, clause.Table{Name: db.NamingStrategy.TableName("parquet_run_markers")}).Error
		},
	}
}

var _ = MigrationChain.Register(NewParquetRunsSchema())
