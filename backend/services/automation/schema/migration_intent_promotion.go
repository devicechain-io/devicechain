// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"context"
	"database/sql"
	"errors"
	"math/rand/v2"
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"

	"github.com/devicechain-io/dc-microservice/rdb"
)

// Lock waits and run time of one DDL step, and how many times a step that lost its lock wait
// (55P03) or a deadlock (40P01) is tried again. Tests shorten them.
var (
	promotionLockTimeout      = "500ms"
	promotionStatementTimeout = "10s"
	promotionDDLAttempts      = 5
)

// inBoundedTransaction runs step in its own transaction with short lock and statement
// timeouts, retrying the whole transaction when it loses the lock wait.
func inBoundedTransaction(db *gorm.DB, step func(*gorm.DB) error) error {
	ctx, cancel := context.WithTimeout(db.Statement.Context, 60*time.Second)
	defer cancel()
	for n := 1; ; n++ {
		err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			for _, q := range []string{"SET LOCAL lock_timeout = '" + promotionLockTimeout + "'", "SET LOCAL statement_timeout = '" + promotionStatementTimeout + "'"} {
				if err := tx.Exec(q).Error; err != nil {
					return err
				}
			}
			return step(tx)
		})
		if err == nil || n >= promotionDDLAttempts || (!rdb.IsLockNotAvailable(err) && !rdb.IsDeadlock(err)) {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(100*time.Millisecond + rand.N(200*time.Millisecond)):
		}
	}
}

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
			if db.Dialector.Name() == "sqlite" {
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
				return db.Exec(`CREATE TRIGGER IF NOT EXISTS intent_draft_authors
					AFTER UPDATE OF draft_digest ON intents FOR EACH ROW
					WHEN NEW.draft_digest IS DISTINCT FROM OLD.draft_digest
						AND NEW.draft_authors IS NOT DISTINCT FROM OLD.draft_authors
					BEGIN UPDATE intents SET draft_authors = NULL WHERE id = NEW.id; END`).Error
			}
			// Each statement group below is its own short transaction. A table lock that live
			// writers hold ends in a lock timeout and a bounded retry, never in a queue that
			// blocks every reader and writer of the table behind this job.
			steps := []func(*gorm.DB) error{
				func(tx *gorm.DB) error {
					return tx.Exec(`ALTER TABLE intents ADD COLUMN IF NOT EXISTS draft_authors text`).Error
				},
				func(tx *gorm.DB) error {
					return tx.Exec(`ALTER TABLE intent_versions ADD COLUMN IF NOT EXISTS authors text`).Error
				},
				func(tx *gorm.DB) error {
					// Old writers omit draft_authors. Invalidate on their first changed digest
					// so a second edit returning to the original digest cannot restore authorship.
					if err := tx.Exec(`CREATE OR REPLACE FUNCTION invalidate_intent_draft_authors() RETURNS trigger LANGUAGE plpgsql AS $$
				BEGIN
					IF NEW.draft_digest IS DISTINCT FROM OLD.draft_digest
						AND NEW.draft_authors IS NOT DISTINCT FROM OLD.draft_authors THEN
						NEW.draft_authors := NULL;
					END IF;
					RETURN NEW;
				END; $$`).Error; err != nil {
						return err
					}
					return tx.Exec(`CREATE OR REPLACE TRIGGER intent_draft_authors
				BEFORE UPDATE OF draft_digest ON intents FOR EACH ROW
				EXECUTE FUNCTION invalidate_intent_draft_authors()`).Error
				},
			}
			for _, step := range steps {
				if err := inBoundedTransaction(db, step); err != nil {
					return err
				}
			}
			return nil
		},
		Rollback: func(*gorm.DB) error { return errors.New("intent promotion storage cannot be rolled back") },
	}
}
