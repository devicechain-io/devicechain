// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"errors"
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

const IntentPromotionSchemaID = "20270404120000"

var _ = MigrationChain.Register(NewIntentPromotionSchema())

type intentActuationPolicySnapshot struct {
	TenantId     string    `gorm:"primaryKey;size:128;not null"`
	Enabled      bool      `gorm:"not null"`
	Generation   int64     `gorm:"not null"`
	Installation string    `gorm:"size:64;not null"`
	ChangedAt    time.Time `gorm:"not null"`
	ChangedBy    string    `gorm:"size:320;not null"`
}

func (intentActuationPolicySnapshot) TableName() string { return "intent_actuation_policies" }

type intentPromotionSnapshot struct {
	TenantId  string `gorm:"primaryKey;size:128;not null"`
	Digest    string `gorm:"primaryKey;size:71;not null"`
	Evidence  string `gorm:"type:text;not null"`
	Reviews   string `gorm:"type:text;not null"`
	RevokedAt *time.Time
	RevokedBy *string `gorm:"size:320"`
}

func (intentPromotionSnapshot) TableName() string { return "intent_promotions" }

// NewIntentPromotionSchema adds review storage that no evaluator or effect writer consumes.
func NewIntentPromotionSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: IntentPromotionSchemaID,
		Migrate: func(db *gorm.DB) error {
			for _, snapshot := range []any{&intentActuationPolicySnapshot{}, &intentPromotionSnapshot{}} {
				if !db.Migrator().HasTable(snapshot) {
					if err := db.Migrator().CreateTable(snapshot); err != nil {
						return err
					}
				}
			}
			return nil
		},
		Rollback: func(*gorm.DB) error { return errors.New("intent promotion storage cannot be rolled back") },
	}
}
