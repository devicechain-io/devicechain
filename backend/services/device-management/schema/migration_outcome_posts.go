// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

type outcomePostSnapshot struct {
	TenantId                string    `gorm:"primaryKey;size:128;index:ix_outcome_budget;uniqueIndex:uix_outcome_decision;uniqueIndex:uix_outcome_step;not null"`
	LineId                  int64     `gorm:"primaryKey;autoIncrement:false;not null"`
	Incarnation             int64     `gorm:"index:ix_outcome_budget;not null"`
	ConfigKey               string    `gorm:"size:128;index:ix_outcome_budget;not null"`
	PermitId                int64     `gorm:"uniqueIndex:uix_outcome_step;not null"`
	StepNumber              int64     `gorm:"uniqueIndex:uix_outcome_step;not null;default:1"`
	DecisionDigest          string    `gorm:"size:71;uniqueIndex:uix_outcome_decision;not null"`
	Before, After, Revision int64     `gorm:"not null"`
	PostedAt                time.Time `gorm:"index:ix_outcome_budget;not null"`
	Digest                  string    `gorm:"size:71;not null;default:''"`
	KeyGeneration           int64
	BeforeReading           int64
	Rising, Progress        bool
	AppliedAt               *time.Time
}

func (outcomePostSnapshot) TableName() string { return "outcome_posts" }

type outcomeCursor struct {
	Observation *string
	StepNumber  int64 `gorm:"not null;default:0"`
	CompleteAt  *time.Time
}

func (outcomeCursor) TableName() string { return "outcome_offers" }

var OutcomePostsSchema = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270615000007",
	Migrate: func(db *gorm.DB) error {
		if err := db.AutoMigrate(&outcomePostSnapshot{}); err != nil {
			return err
		}
		add := func(tx *gorm.DB) error { return tx.AutoMigrate(&outcomeCursor{}) }
		if db.Dialector.Name() == "postgres" {
			return rdb.AlterBusyTables(db.Statement.Context, db, rdb.AccessExclusive, []string{writerSchema + "outcome_offers"}, add)
		}
		return add(db)
	},
})
