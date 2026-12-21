// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(newOTAAssignmentReceiptsSchema())

func newOTAAssignmentReceiptsSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270412000100",
		Migrate: func(tx *gorm.DB) error {
			type otaAssignmentReceipt struct {
				TenantId          string `gorm:"primaryKey;size:128;not null"`
				SourceInstance    string `gorm:"primaryKey;size:128;not null"`
				OperationID       int64  `gorm:"primaryKey;autoIncrement:false;not null"`
				LineID            int64  `gorm:"primaryKey;autoIncrement:false;not null"`
				DeviceToken       string `gorm:"size:128;not null"`
				DeviceIncarnation int64  `gorm:"not null"`
				ArtifactID        uint   `gorm:"not null"`
				ArtifactToken     string `gorm:"size:128;not null"`
				Digest            string `gorm:"size:71;not null"`
				Component         string `gorm:"size:64;not null"`
				MinimumTrust      string `gorm:"size:16;not null"`
				AssignmentToken   string `gorm:"size:128;not null"`
				AttemptToken      string `gorm:"size:128;not null"`
				RefusalCode       string `gorm:"size:64;not null"`
				RefusalDetail     string `gorm:"type:text;not null"`
			}
			// The key and table are created in one statement. The varchar tenant_id
			// makes the receipt a direct tenant-purge table even on v1.18.
			if tx.Migrator().HasTable(&otaAssignmentReceipt{}) {
				return nil
			}
			return tx.Migrator().CreateTable(&otaAssignmentReceipt{})
		},
	}
}
