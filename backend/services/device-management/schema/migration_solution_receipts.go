// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewSolutionReceiptsSchema())

// solutionReceipt is this migration's own column snapshot, never the live model.
type solutionReceipt struct {
	ID              uint      `gorm:"primarykey"`
	CreatedAt       time.Time `gorm:"not null"`
	TenantId        string    `gorm:"size:128;not null;uniqueIndex:uix_solution_receipts_request,priority:1"`
	RequestId       string    `gorm:"size:128;not null;uniqueIndex:uix_solution_receipts_request,priority:2"`
	Digest          string    `gorm:"size:80;not null"`
	ProfileToken    string    `gorm:"size:128;not null"`
	DeviceTypeToken string    `gorm:"size:128;not null"`
}

// NewSolutionReceiptsSchema adds one table: which request of a solution setup created which profile
// and device type. A new table with a tenant column, so older pods never read or write it and the
// tenant purge classifies it directly. AutoMigrate makes a replay after a failure a no-op.
func NewSolutionReceiptsSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID:      "20270601000001",
		Migrate: func(tx *gorm.DB) error { return tx.AutoMigrate(&solutionReceipt{}) },
		Rollback: func(tx *gorm.DB) error {
			return dropTables(tx, []string{"solution_receipts"})
		},
	}
}
