// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewGateCrossings())

// Frozen migration snapshot. Never replace this with the live GateCrossing model.
type gateCrossingsSchema struct {
	Tenant      string    `gorm:"column:tenant;type:varchar(256);primaryKey;not null"`
	GateToken   string    `gorm:"column:gate_token;type:varchar(256);primaryKey;not null"`
	CrossedAt   time.Time `gorm:"column:crossed_at;primaryKey;not null;index:idx_gate_crossings_crossed_at"`
	DeviceToken string    `gorm:"column:device_token;type:varchar(256);primaryKey;not null"`
	Direction   string    `gorm:"column:direction;type:varchar(16);primaryKey;not null"`
	Side        float64   `gorm:"column:side;not null"`
	Up          float64   `gorm:"column:up;not null"`
	Speed       float64   `gorm:"column:speed;not null"`
	GapMillis   float64   `gorm:"column:gap_millis;not null"`
}

func (gateCrossingsSchema) TableName() string { return "gate_crossings" }

// NewGateCrossings adds the table of passages through gates. Additive: a replica older than it
// neither reads nor writes the table. AutoMigrate tolerates replay.
func NewGateCrossings() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID:      "20270601000042",
		Migrate: func(tx *gorm.DB) error { return tx.AutoMigrate(&gateCrossingsSchema{}) },
		Rollback: func(tx *gorm.DB) error {
			return tx.Migrator().DropTable(&gateCrossingsSchema{})
		},
	}
}
