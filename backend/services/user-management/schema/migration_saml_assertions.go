// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	"github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewSamlAssertionsMigration())

// samlConnectionAnswers is what this migration adds to iam_saml_connections. The key pair is
// repeated because the new table refers to it.
type samlConnectionAnswers struct {
	ConnectionID uint   `gorm:"primaryKey;autoIncrement:false"`
	TenantId     string `gorm:"not null;size:128"`
	// AllowedAuthnContexts is a JSON list. Empty, the default, allows nobody in.
	AllowedAuthnContexts string `gorm:"type:text;not null;default:'[]'"`

	Assertions []samlAssertion `gorm:"foreignKey:ConnectionID,TenantId;references:ConnectionID,TenantId;constraint:OnDelete:CASCADE"`
}

func (samlConnectionAnswers) TableName() string { return "iam_saml_connections" }

// samlAssertion is one assertion that was used. The primary key is the whole protection: of any
// number of pods that are given the same assertion, one inserts it.
type samlAssertion struct {
	ConnectionID uint      `gorm:"primaryKey;autoIncrement:false;index:idx_iam_saml_assertions_expires,priority:1"`
	AssertionID  string    `gorm:"primaryKey;size:256"`
	TenantId     string    `gorm:"not null;size:128;index"`
	ExpiresAt    time.Time `gorm:"not null;index:idx_iam_saml_assertions_expires,priority:2"`
}

func (samlAssertion) TableName() string { return "iam_saml_assertions" }

// NewSamlAssertionsMigration adds what answering a SAML sign-in needs: which ways of
// authenticating a connection accepts, and the assertions already used. Additive and re-runnable.
// Only SAML connections use either table, so nobody's sign-in waits for its locks.
func NewSamlAssertionsMigration() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270622000102",
		Migrate: func(db *gorm.DB) error {
			return db.AutoMigrate(&samlConnectionAnswers{}, &samlAssertion{})
		},
	}
}
