// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"time"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewBulkCommandReceiptsSchema())

// NewBulkCommandReceiptsSchema adds the receipts of commands handed over by bulk changes. The
// table is new, so a pod of the previous release neither reads nor writes it, and its varchar
// tenant_id puts it under the ordinary tenant purge.
func NewBulkCommandReceiptsSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270601000111",
		Migrate: func(tx *gorm.DB) error {
			type bulkCommandReceipt struct {
				TenantId       string    `gorm:"primaryKey;size:128;not null"`
				SourceInstance string    `gorm:"primaryKey;size:128;not null"`
				OperationID    int64     `gorm:"primaryKey;autoIncrement:false;not null"`
				LineID         int64     `gorm:"primaryKey;autoIncrement:false;not null"`
				RequestDigest  string    `gorm:"size:64;not null"`
				DeviceToken    string    `gorm:"size:128;not null"`
				CommandToken   string    `gorm:"size:128;not null"`
				RefusalCode    string    `gorm:"size:64;not null"`
				RefusalDetail  string    `gorm:"type:text;not null"`
				CreatedAt      time.Time `gorm:"not null"`
			}
			if tx.Migrator().HasTable(&bulkCommandReceipt{}) {
				return nil
			}
			return tx.Migrator().CreateTable(&bulkCommandReceipt{})
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("bulk command receipts must survive rollback: without one a repeated handoff would send twice")
		},
	}
}
