// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"errors"
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
	gormschema "gorm.io/gorm/schema"
)

// PostgreSQL evaluates the clock when it inserts the row, after taking its
// table lock. A transaction-start timestamp could put a late insert in a sealed day.
type receiptClock time.Time

func (receiptClock) GormDataType() string { return "time" }

func (receiptClock) GormDBDataType(db *gorm.DB, _ *gormschema.Field) string {
	if db.Dialector.Name() == "sqlite" {
		return "datetime DEFAULT CURRENT_TIMESTAMP"
	}
	return "timestamptz DEFAULT clock_timestamp()"
}

type connectorReceiptSnapshot struct {
	TenantId    string       `gorm:"size:128;primaryKey"`
	DispatchKey string       `gorm:"size:128;primaryKey"`
	AdmittedAt  receiptClock `gorm:"not null"`
}

func (connectorReceiptSnapshot) TableName() string { return "tenant_usage_connector_receipts" }

var _ = MigrationChain.Register(NewUsageConnectorReceiptsMigration())

func NewUsageConnectorReceiptsMigration() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20261210120000",
		Migrate: func(tx *gorm.DB) error {
			if tx.Migrator().HasTable(&connectorReceiptSnapshot{}) {
				return nil
			}
			return tx.Migrator().CreateTable(&connectorReceiptSnapshot{})
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("connector dispatch usage receipts cannot be rolled back without losing billable usage")
		},
	}
}
