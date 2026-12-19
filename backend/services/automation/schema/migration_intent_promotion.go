// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"database/sql"
	"errors"
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

const IntentPromotionSchemaID = "20270405000121"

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

type intentDraftAuthorsSnapshot struct {
	DraftAuthors sql.NullString `gorm:"type:text"`
}

func (intentDraftAuthorsSnapshot) TableName() string { return "intents" }

type intentVersionAuthorsSnapshot struct {
	Authors sql.NullString `gorm:"type:text"`
}

func (intentVersionAuthorsSnapshot) TableName() string { return "intent_versions" }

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
			for _, column := range []struct {
				table any
				field string
			}{
				{&intentDraftAuthorsSnapshot{}, "DraftAuthors"},
				{&intentVersionAuthorsSnapshot{}, "Authors"},
			} {
				if !db.Migrator().HasColumn(column.table, column.field) {
					if err := db.Migrator().AddColumn(column.table, column.field); err != nil {
						return err
					}
				}
			}
			// Old writers omit draft_authors. Invalidate on their first changed digest
			// so a second edit returning to the original digest cannot restore authorship.
			if db.Dialector.Name() == "sqlite" {
				return db.Exec(`CREATE TRIGGER IF NOT EXISTS intent_draft_authors
					AFTER UPDATE OF draft_digest ON intents FOR EACH ROW
					WHEN NEW.draft_digest IS DISTINCT FROM OLD.draft_digest
						AND NEW.draft_authors IS NOT DISTINCT FROM OLD.draft_authors
					BEGIN UPDATE intents SET draft_authors = NULL WHERE id = NEW.id; END`).Error
			}
			if err := db.Exec(`CREATE OR REPLACE FUNCTION invalidate_intent_draft_authors() RETURNS trigger LANGUAGE plpgsql AS $$
				BEGIN
					IF NEW.draft_digest IS DISTINCT FROM OLD.draft_digest
						AND NEW.draft_authors IS NOT DISTINCT FROM OLD.draft_authors THEN
						NEW.draft_authors := NULL;
					END IF;
					RETURN NEW;
				END; $$`).Error; err != nil {
				return err
			}
			return db.Exec(`CREATE OR REPLACE TRIGGER intent_draft_authors
				BEFORE UPDATE OF draft_digest ON intents FOR EACH ROW
				EXECUTE FUNCTION invalidate_intent_draft_authors()`).Error
		},
		Rollback: func(*gorm.DB) error { return errors.New("intent promotion storage cannot be rolled back") },
	}
}
