// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

type outcomeOfferSnapshot struct {
	TenantId             string    `gorm:"primaryKey;size:128;not null"`
	ReviewDigest         string    `gorm:"primaryKey;size:71;not null"`
	Token                string    `gorm:"size:128;not null"`
	Version              int32     `gorm:"not null"`
	TermsDigest          string    `gorm:"size:71;not null"`
	Review, Reviewers    string    `gorm:"type:text;not null"`
	ExpiresAt, CreatedAt time.Time `gorm:"not null"`
	RevokedAt            *time.Time
}

func (outcomeOfferSnapshot) TableName() string { return "outcome_offers" }

var OutcomeOffersSchema = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270615000005",
	Migrate: func(db *gorm.DB) error {
		row := &outcomeOfferSnapshot{}
		if !db.Migrator().HasTable(row) {
			if err := db.Migrator().CreateTable(row); err != nil {
				return err
			}
		}
		return db.Exec("CREATE UNIQUE INDEX IF NOT EXISTS uix_outcome_offers_open ON outcome_offers (tenant_id, token, version) WHERE revoked_at IS NULL").Error
	},
})
