// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// NewReplayQuotaEpochSchema adds the database epoch to accounts and grants.
// Empty epochs preserve older inserts and cause a conservative reset on first use.
func NewReplayQuotaEpochSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20261204120200",
		Migrate: func(tx *gorm.DB) error {
			return tx.Transaction(func(step *gorm.DB) error {
				if err := step.Exec("SET LOCAL lock_timeout = '2s'").Error; err != nil {
					return err
				}
				if err := step.Exec(`ALTER TABLE "event-management".replay_quota_accounts
					ADD COLUMN IF NOT EXISTS epoch text NOT NULL DEFAULT ''`).Error; err != nil {
					return err
				}
				return step.Exec(`ALTER TABLE "event-management".replay_quota_reservations
					ADD COLUMN IF NOT EXISTS epoch text NOT NULL DEFAULT ''`).Error
			})
		},
	}
}

var _ = MigrationChain.Register(NewReplayQuotaEpochSchema())
