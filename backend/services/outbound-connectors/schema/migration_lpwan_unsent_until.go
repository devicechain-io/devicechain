// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewLpwanUnsentUntilSchema())

// NewLpwanUnsentUntilSchema adds a lease for proven pre-transmission
// failures. Rows written by older pods have no such evidence.
func NewLpwanUnsentUntilSchema() *gormigrate.Migration {
	type lpwanPendingAck struct {
		UnsentUntil *time.Time
	}
	return &gormigrate.Migration{
		ID: "20270304000000",
		Migrate: func(tx *gorm.DB) error {
			m := tx.Migrator()
			if m.HasColumn(&lpwanPendingAck{}, "UnsentUntil") {
				return nil
			}
			return m.AddColumn(&lpwanPendingAck{}, "UnsentUntil")
		},
		Rollback: func(*gorm.DB) error { return nil },
	}
}
