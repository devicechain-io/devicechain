// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"errors"
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

type assistantOptInSnapshot struct {
	TenantId  string    `gorm:"primaryKey;size:128;not null"`
	Enabled   bool      `gorm:"not null"`
	ChangedAt time.Time `gorm:"not null"`
	ChangedBy string    `gorm:"size:320;not null"`
}

func (assistantOptInSnapshot) TableName() string { return "ai_assistant_opt_ins" }

var _ = MigrationChain.Register(NewAssistantOptInMigration())

// NewAssistantOptInMigration adds the tenant's own switch for the Console assistant. No earlier
// release reads or writes the table, and a tenant with no row is off.
func NewAssistantOptInMigration() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270622090000",
		Migrate: func(tx *gorm.DB) error {
			if tx.Migrator().HasTable(&assistantOptInSnapshot{}) {
				return nil
			}
			return tx.Migrator().CreateTable(&assistantOptInSnapshot{})
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("the assistant opt-in cannot be rolled back without losing each tenant's choice")
		},
	}
}
