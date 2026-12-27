// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewBoardReportTestsSchema())

// NewBoardReportTestsSchema adds what counts the tests an owner sends of a report: the start of
// the hour they are counted in, and how many were sent in it. A report made before it has sent
// none, which is what the defaults say.
func NewBoardReportTestsSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270601000153",
		Migrate: func(tx *gorm.DB) error {
			return tx.Exec(`ALTER TABLE "notification-management".board_reports
				ADD COLUMN IF NOT EXISTS test_window timestamp with time zone,
				ADD COLUMN IF NOT EXISTS test_count smallint NOT NULL DEFAULT 0;`).Error
		},
		Rollback: func(tx *gorm.DB) error { return nil },
	}
}
