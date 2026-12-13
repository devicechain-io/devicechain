// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewDelegatedAlarmDecisionsSchema())

// Frozen separately from submissions. The varchar tenant key lets older purge
// workers discover the table as direct tenant data.
type delegatedAlarmDecision struct {
	TenantId      string    `gorm:"size:128;primaryKey;not null"`
	ProposalToken string    `gorm:"size:64;primaryKey;not null"`
	Decision      string    `gorm:"size:16;not null"`
	Actor         string    `gorm:"size:320;not null"`
	Digest        string    `gorm:"size:80;not null"`
	DecidedAt     time.Time `gorm:"not null"`
	EffectRef     string    `gorm:"size:128;not null"`
}

// NewDelegatedAlarmDecisionsSchema adds the terminal record without changing
// any receipt. The composite primary key is created with the table.
func NewDelegatedAlarmDecisionsSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270218000000",
		Migrate: func(tx *gorm.DB) error {
			return tx.AutoMigrate(&delegatedAlarmDecision{})
		},
		Rollback: func(tx *gorm.DB) error {
			return dropTables(tx, []string{"delegated_alarm_decisions"})
		},
	}
}
