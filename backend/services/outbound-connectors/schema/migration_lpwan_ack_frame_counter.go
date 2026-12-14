// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewLpwanAckFrameCounterSchema())

// NewLpwanAckFrameCounterSchema preserves device acknowledgements across
// response retries. Old writers omit the column, which means no evidence yet.
func NewLpwanAckFrameCounterSchema() *gormigrate.Migration {
	// A local snapshot keeps the derived, area-prefixed table name.
	type lpwanPendingAck struct {
		AckFrameCounter *int64
	}
	return &gormigrate.Migration{
		ID: "20261213120000",
		Migrate: func(tx *gorm.DB) error {
			m := tx.Migrator()
			if m.HasColumn(&lpwanPendingAck{}, "AckFrameCounter") {
				return nil
			}
			return m.AddColumn(&lpwanPendingAck{}, "AckFrameCounter")
		},
		Rollback: func(*gorm.DB) error { return nil },
	}
}
