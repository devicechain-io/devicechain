// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(newCampaignFiringEvidenceSchema())

func newCampaignFiringEvidenceSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270112161203",
		Migrate: func(tx *gorm.DB) error {
			return tx.Exec(`ALTER TABLE command_batches ADD COLUMN IF NOT EXISTS control_firing_evidence jsonb`).Error
		},
	}
}
