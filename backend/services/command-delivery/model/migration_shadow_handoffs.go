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
	BootID       string    `gorm:"type:text;primaryKey"`
	PodName      string    `gorm:"not null"`
	PodUID       string    `gorm:"column:pod_uid;not null"`
	NodeName     string    `gorm:"not null"`
	Release      string    `gorm:"not null"`
	ProcessKeyID string    `gorm:"not null;check:shadow_process_key,process_key_id = boot_id"`
	StartedAt    time.Time `gorm:"not null"`
	// v1.18 purge requires a recognizable column. No row may belong to a tenant.
	TenantID *string `gorm:"type:varchar(128);check:shadow_instance_only,tenant_id IS NULL"`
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
