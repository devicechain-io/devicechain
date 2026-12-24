// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// No foreign key or backfill. A warm old pod's SELECT * must keep its shape.
type dispatchAttemptSnapshot struct {
	TenantId      string `gorm:"primaryKey;size:128"`
	CommandID     uint   `gorm:"primaryKey;autoIncrement:false"`
	DispatchNonce string `gorm:"primaryKey;check:attempt_nonce,dispatch_nonce <> ''"`
	Route         string `gorm:"not null;check:attempt_route,route = 'lwm2m'"`
	Provenance    string `gorm:"not null"`
	RecoveryOnly  bool   `gorm:"not null;default:false"`
}

func (dispatchAttemptSnapshot) TableName() string { return "command_dispatch_attempts" }

var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270418000001",
	Migrate: func(db *gorm.DB) error {
		m := db.Migrator()
		if m.HasTable(&dispatchAttemptSnapshot{}) {
			return nil
		}
		return m.CreateTable(&dispatchAttemptSnapshot{})
	},
	Rollback: func(*gorm.DB) error { return errors.New("cannot discard dispatch recovery restrictions") },
})
