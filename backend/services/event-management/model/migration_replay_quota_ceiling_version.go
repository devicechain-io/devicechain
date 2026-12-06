// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// NewReplayQuotaCeilingVersionSchema records the authority version independently
// of the quota generation. The default preserves inserts by older writers.
func NewReplayQuotaCeilingVersionSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20261204120100",
		Migrate: func(tx *gorm.DB) error {
			return tx.Transaction(func(step *gorm.DB) error {
				if err := step.Exec("SET LOCAL lock_timeout = '2s'").Error; err != nil {
					return err
				}
				return step.Exec(`ALTER TABLE "event-management".replay_quota_accounts
					ADD COLUMN IF NOT EXISTS ceiling_version bigint NOT NULL DEFAULT 0`).Error
			})
		},
	}
}

var _ = MigrationChain.Register(NewReplayQuotaCeilingVersionSchema())
