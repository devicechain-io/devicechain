// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewOperationObserverSchema())

// NewOperationObserverSchema keeps what the Observer itself last saw of a cloud operation
// beside the latest report from anyone. cloud_operations.status is overwritten by runners
// and the Observer alike, so on its own it cannot prove that the Observer saw anything.
//
// Rows recorded earlier keep a NULL observer_status, which proves nothing, until the next
// listing. An older manager does not write the column, so its reports prove nothing either.
func NewOperationObserverSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270320005000",
		Migrate: func(tx *gorm.DB) error {
			return tx.Exec("ALTER TABLE cloud_operations ADD COLUMN IF NOT EXISTS observer_status text").Error
		},
	}
}
