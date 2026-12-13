// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewLpwanAckRetryIndex())

// NewLpwanAckRetryIndex lets the sweep walk only recorded acknowledgements in lease order.
func NewLpwanAckRetryIndex() *gormigrate.Migration {
	type lpwanPendingAck struct {
		SettlingUntil   *time.Time `gorm:"index:idx_lpwan_pending_acks_retry,where:ack_frame_counter IS NOT NULL"`
		AckFrameCounter *int64
	}
	return &gormigrate.Migration{
		ID: "20270303000000",
		Migrate: func(tx *gorm.DB) error {
			const index = "idx_lpwan_pending_acks_retry"
			m := tx.Migrator()
			if m.HasIndex(&lpwanPendingAck{}, index) {
				return nil
			}
			return m.CreateIndex(&lpwanPendingAck{}, index)
		},
		Rollback: func(*gorm.DB) error { return nil },
	}
}
