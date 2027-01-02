// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"errors"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

type assistantDailyTurnsSnapshot struct {
	TenantId string `gorm:"primaryKey;size:128;not null"`
	Day      string `gorm:"primaryKey;size:10;not null"`
	Turns    int64  `gorm:"not null"`
}

func (assistantDailyTurnsSnapshot) TableName() string { return "ai_assistant_daily_turns" }

var _ = MigrationChain.Register(NewAssistantDailyTurnsMigration())

// NewAssistantDailyTurnsMigration adds the count of each tenant's assistant questions per UTC
// day. No earlier release reads or writes the table.
func NewAssistantDailyTurnsMigration() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270622100000",
		Migrate: func(tx *gorm.DB) error {
			if tx.Migrator().HasTable(&assistantDailyTurnsSnapshot{}) {
				return nil
			}
			return tx.Migrator().CreateTable(&assistantDailyTurnsSnapshot{})
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("the assistant's daily count cannot be rolled back without giving spent questions back")
		},
	}
}
