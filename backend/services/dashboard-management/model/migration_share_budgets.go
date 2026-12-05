// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20261204092000",
	Migrate: func(tx *gorm.DB) error {
		return tx.Exec(`CREATE TABLE IF NOT EXISTS "dashboard-management".dashboard_share_budgets (
			bucket varchar(160) PRIMARY KEY,
			window_minute bigint NOT NULL,
			spent bigint NOT NULL,
			admitted bigint NOT NULL,
			throttled bigint NOT NULL,
			allowed boolean NOT NULL
		)`).Error
	},
})
