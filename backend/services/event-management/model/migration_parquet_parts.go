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

// Frozen at 20270622000404. The destination is pinned by the parent run.
type parquetPartSnapshot struct {
	TenantId          string    `gorm:"primaryKey;type:varchar(128)"`
	RunID             string    `gorm:"primaryKey"`
	Kind              string    `gorm:"primaryKey"`
	Ordinal           int64     `gorm:"primaryKey;autoIncrement:false"`
	State             string    `gorm:"not null;check:parquet_parts_state,state IN ('FROZEN','VERIFIED','ABANDONED')"`
	Day               time.Time `gorm:"type:date;not null"`
	WindowStart       time.Time `gorm:"not null"`
	WindowEnd         time.Time `gorm:"not null"`
	AfterOccurredTime *time.Time
	AfterPayloadID    []byte
	FirstOccurredTime time.Time `gorm:"not null"`
	FirstPayloadID    []byte    `gorm:"not null"`
	LastOccurredTime  time.Time `gorm:"not null"`
	LastPayloadID     []byte    `gorm:"not null"`
	EncoderVersion    string    `gorm:"not null"`
	ObjectKey         string    `gorm:"not null"`
	Length            int64     `gorm:"not null"`
	SHA256            []byte    `gorm:"column:sha256;not null"`
	RowCount          int64     `gorm:"not null"`
	Deltas            []byte
}

type parquetProgressSnapshot struct {
	WindowStart      *time.Time
	WindowEnd        *time.Time
	SeekOccurredTime *time.Time
	SeekPayloadID    []byte
	ScanComplete     bool  `gorm:"not null;default:false"`
	NextOrdinal      int64 `gorm:"not null;default:0"`
	EncoderVersion   *string
	RootKey          *string
	RootBytes        []byte
	RootSHA256       []byte `gorm:"column:root_sha256"`
	RootLength       *int64
	MarkerCount      *int64
	NewRows          *int64
	AlreadyPublished *int64
	Missing          *int64
	GapSummary       []byte
}

type parquetResultSnapshot struct {
	Found            int64 `gorm:"not null;default:0"`
	NewRows          int64 `gorm:"not null;default:0"`
	AlreadyPublished int64 `gorm:"not null;default:0"`
	GapReason        *string
	ConfirmedAt      *time.Time
}

func (parquetPartSnapshot) TableName(n schema.Namer) string     { return n.TableName("parquet_parts") }
func (parquetProgressSnapshot) TableName(n schema.Namer) string { return n.TableName("parquet_runs") }
func (parquetResultSnapshot) TableName(n schema.Namer) string {
	return n.TableName("parquet_run_markers")
}

func NewParquetPartsSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270622000404",
		Migrate: func(db *gorm.DB) error {
			if err := createMissingTables(db, &parquetPartSnapshot{}); err != nil {
				return err
			}
			parts := clause.Table{Name: db.NamingStrategy.TableName("parquet_parts")}
			if err := db.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS uix_parquet_parts_frozen
				ON ? (tenant_id, run_id) WHERE state = 'FROZEN'`, parts).Error; err != nil {
				return err
			}
			add := func(tx *gorm.DB) error {
				for _, shape := range []any{&parquetProgressSnapshot{}, &parquetResultSnapshot{}} {
					stmt := &gorm.Statement{DB: tx}
					if err := stmt.Parse(shape); err != nil {
						return err
					}
					for _, col := range stmt.Schema.DBNames {
						m := tx.Migrator()
						if tx.Dialector.Name() == "postgres" {
							typ := m.FullDataTypeOf(stmt.Schema.FieldsByDBName[col])
							if err := tx.Exec("ALTER TABLE ? ADD COLUMN IF NOT EXISTS ? ?", clause.Table{Name: stmt.Schema.Table}, clause.Column{Name: col}, typ).Error; err != nil {
								return err
							}
						} else if !m.HasColumn(shape, col) {
							if err := m.AddColumn(shape, col); err != nil {
								return err
							}
						}
					}
				}
				return nil
			}
			if db.Dialector.Name() != "postgres" {
				return add(db)
			}
			ctx, cancel := context.WithTimeout(db.Statement.Context, time.Minute)
			defer cancel()
			return rdb.AlterBusyTables(ctx, db, rdb.AccessExclusive,
				[]string{`"event-management".parquet_runs`, `"event-management".parquet_run_markers`}, add)
		},
	}
}

var _ = MigrationChain.Register(NewParquetPartsSchema())
