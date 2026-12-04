// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// NewFailedEventProvenanceSchema adds nullable columns so v1.11 can still insert
// rows and missing provenance remains distinguishable from an explicit unknown.
func NewFailedEventProvenanceSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20261202001612",
		Migrate: func(tx *gorm.DB) error {
			return tx.Exec(`ALTER TABLE "event-management".failed_event_records
				ADD COLUMN IF NOT EXISTS principal_kind integer,
				ADD COLUMN IF NOT EXISTS principal_id varchar(128),
				ADD COLUMN IF NOT EXISTS failure_stage integer,
				ADD COLUMN IF NOT EXISTS target_device_token varchar(128),
				ADD COLUMN IF NOT EXISTS target_device_incarnation bigint`).Error
		},
		Rollback: func(tx *gorm.DB) error {
			return tx.Exec(`ALTER TABLE "event-management".failed_event_records
				DROP COLUMN IF EXISTS target_device_incarnation,
				DROP COLUMN IF EXISTS target_device_token,
				DROP COLUMN IF EXISTS failure_stage,
				DROP COLUMN IF EXISTS principal_id,
				DROP COLUMN IF EXISTS principal_kind`).Error
		},
	}
}

var _ = MigrationChain.Register(NewFailedEventProvenanceSchema())
