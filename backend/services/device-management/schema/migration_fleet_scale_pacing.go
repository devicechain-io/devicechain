// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"database/sql"
	"errors"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewFleetScalePacingSchema())

// The owner is the tenant token, or the empty string for the instance.
// Keep it in tenant_id so even the previous release's purge finds it.
type fleetScalePaceWindow struct {
	Scope       string `gorm:"primaryKey;size:16"`
	TenantID    string `gorm:"primaryKey;size:128"`
	WindowStart sql.NullTime
	Issued      int32 `gorm:"not null;default:0"`
}

func (fleetScalePaceWindow) TableName() string { return "fleet_scale_pace_windows" }

// NewFleetScalePacingSchema adds no rows and leaves operation windows intact.
func NewFleetScalePacingSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270311120001",
		Migrate: func(db *gorm.DB) error {
			return db.AutoMigrate(&fleetScalePaceWindow{})
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("cannot discard shared fleet permit windows")
		},
	}
}
