// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

type assistantTurnRecordSnapshot struct {
	Id       string    `gorm:"primaryKey;size:26;not null"`
	TenantId string    `gorm:"size:128;not null;index:idx_ai_assistant_turn_records_tenant_ended,priority:1"`
	AskedBy  string    `gorm:"size:320;not null"`
	EndedAt  time.Time `gorm:"not null;index:idx_ai_assistant_turn_records_tenant_ended,priority:2"`
	Outcome  string    `gorm:"size:32;not null"`
}

func (assistantTurnRecordSnapshot) TableName() string { return "ai_assistant_turn_records" }

var _ = MigrationChain.Register(NewAssistantTurnRecordsMigration())

// NewAssistantTurnRecordsMigration adds the 30-day record of who used the assistant. No earlier
// release reads or writes the table.
func NewAssistantTurnRecordsMigration() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270622110000",
		// AutoMigrate, so a replay after a failure between the table and its index adds the index.
		Migrate:  func(tx *gorm.DB) error { return tx.AutoMigrate(&assistantTurnRecordSnapshot{}) },
		Rollback: func(tx *gorm.DB) error { return tx.Migrator().DropTable(&assistantTurnRecordSnapshot{}) },
	}
}
