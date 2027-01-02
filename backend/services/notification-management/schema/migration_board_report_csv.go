// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewBoardReportCSVSchema())

// NewBoardReportCSVSchema leaves existing reports and firings without CSV consent.
// Each column can be added independently after an interrupted upgrade.
func NewBoardReportCSVSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270622000501",
		Migrate: func(tx *gorm.DB) error {
			type boardReport struct {
				CSVPermission *string `gorm:"size:36"`
			}
			type boardReportRun struct {
				CSVPermission *string `gorm:"size:36"`
			}
			m := tx.Migrator()
			for _, snapshot := range []any{&boardReport{}, &boardReportRun{}} {
				if !m.HasColumn(snapshot, "CSVPermission") {
					if err := m.AddColumn(snapshot, "CSVPermission"); err != nil {
						return err
					}
				}
			}
			return nil
		},
	}
}
