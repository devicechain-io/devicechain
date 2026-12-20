// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"time"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewShadowHandoffsSchema())

type shadowBootSnapshot struct {
	TenantID  string    `gorm:"column:tenant_id;type:varchar(128);primaryKey"`
	BootID    string    `gorm:"column:boot_id;type:text;primaryKey"`
	CreatedAt time.Time `gorm:"column:created_at;not null"`
}

func (shadowBootSnapshot) TableName() string { return "command_shadow_boots" }

func NewShadowHandoffsSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270408000001",
		Migrate: func(db *gorm.DB) error {
			if db.Migrator().HasTable(&shadowBootSnapshot{}) {
				return nil
			}
			return db.Migrator().CreateTable(&shadowBootSnapshot{})
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("cannot discard unresolved broker handoffs")
		},
	}
}
