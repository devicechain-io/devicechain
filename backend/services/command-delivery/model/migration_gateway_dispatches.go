// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"time"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// Frozen snapshot. A table of its own: a pod of the previous release that is still running
// reads command_dispatch_attempts with SELECT *, and its route check knows one route.
type gatewayDispatchSnapshot struct {
	TenantId      string     `gorm:"primaryKey;size:128;index:idx_command_gateway_dispatches_due,priority:1,where:repeat_at IS NOT NULL"`
	CommandID     uint       `gorm:"primaryKey;autoIncrement:false"`
	DispatchNonce string     `gorm:"not null"`
	Gateway       string     `gorm:"not null;size:128"`
	StoreId       string     `gorm:"not null;size:36"`
	DeviceId      uint64     `gorm:"not null"`
	FirstSentAt   time.Time  `gorm:"not null"`
	Repeats       int        `gorm:"not null;default:0"`
	RepeatAt      *time.Time `gorm:"index:idx_command_gateway_dispatches_due,priority:2,where:repeat_at IS NOT NULL"`
}

func (gatewayDispatchSnapshot) TableName() string { return "command_gateway_dispatches" }

var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270601000011",
	Migrate: func(db *gorm.DB) error {
		m := db.Migrator()
		if m.HasTable(&gatewayDispatchSnapshot{}) {
			return nil
		}
		return m.CreateTable(&gatewayDispatchSnapshot{})
	},
	Rollback: func(*gorm.DB) error {
		return errors.New("cannot discard the gateways that hold commands in flight")
	},
})
