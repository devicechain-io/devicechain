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

// v1.18 prepares SELECT * on both intents and intent_versions. Keep their
// result types unchanged. Version zero holds the draft, positive versions
// hold immutable publication evidence.
type intentAuthorshipSnapshot struct {
	TenantId     string         `gorm:"primaryKey;size:128;not null"`
	IntentId     int64          `gorm:"primaryKey;autoIncrement:false;not null"`
	Version      int32          `gorm:"primaryKey;autoIncrement:false;not null"`
	DraftAuthors sql.NullString `gorm:"type:text"`
	Authors      sql.NullString `gorm:"type:text"`
}

func (intentAuthorshipSnapshot) TableName() string { return "intent_authorship" }

// NewIntentPromotionSchema adds review storage that no evaluator or effect writer consumes.
func NewIntentPromotionSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: IntentPromotionSchemaID,
		Migrate: func(db *gorm.DB) error {
			for _, snapshot := range []any{&intentActuationPolicySnapshot{}, &intentPromotionSnapshot{}, &intentAuthorshipSnapshot{}} {
				if !db.Migrator().HasTable(snapshot) {
					if err := db.Migrator().CreateTable(snapshot); err != nil {
						return err
					}
				}
			}
			// Every change of the draft digest or of the published version clears
			// the binding. An old writer's edit away and back would otherwise
			// revive it, and after its publish or rollback the authors it names
			// may have no unpublished work left. A new writer stores its own
			// after the update, in the same transaction.
			if db.Dialector.Name() == "sqlite" {
				return db.Exec(`CREATE TRIGGER IF NOT EXISTS intent_draft_authors
					AFTER UPDATE OF draft_digest, published_version ON intents FOR EACH ROW
					WHEN NEW.draft_digest IS DISTINCT FROM OLD.draft_digest
						OR NEW.published_version IS DISTINCT FROM OLD.published_version
					BEGIN UPDATE intent_authorship SET draft_authors = NULL
					WHERE tenant_id = NEW.tenant_id AND intent_id = NEW.id AND version = 0; END`).Error
			}
			// Between table creation and the grant transaction, the old runtime
			// role cannot touch this empty table yet, and its edit must succeed.
			// Once that role itself holds any grant on the table, a missing
			// privilege must fail the edit, never skip invalidation. A default
			// privilege can give another role (a report reader) a grant at
			// creation, so a grant to somebody else does not count.
			return inBoundedTransaction(db, func(tx *gorm.DB) error {
				if err := tx.Exec(`CREATE OR REPLACE FUNCTION invalidate_intent_draft_authors() RETURNS trigger LANGUAGE plpgsql AS $$
				DECLARE attribution regclass := format('%I.intent_authorship', TG_TABLE_SCHEMA)::regclass;
				BEGIN
				IF (NEW.draft_digest IS DISTINCT FROM OLD.draft_digest OR
					NEW.published_version IS DISTINCT FROM OLD.published_version) AND
					(has_table_privilege(attribution, 'SELECT') OR
					EXISTS (SELECT 1 FROM pg_class c, aclexplode(c.relacl) a JOIN pg_roles r ON r.oid = a.grantee
						WHERE c.oid = attribution AND r.rolname = current_user)) THEN
					EXECUTE format('UPDATE %s SET draft_authors = NULL WHERE tenant_id = $1 AND intent_id = $2 AND version = 0', attribution)
					USING NEW.tenant_id, NEW.id;
				END IF;
				RETURN NEW;
				END; $$`).Error; err != nil {
					return err
				}
				return tx.Exec(`CREATE OR REPLACE TRIGGER intent_draft_authors
				AFTER UPDATE OF draft_digest, published_version ON intents FOR EACH ROW
				EXECUTE FUNCTION invalidate_intent_draft_authors()`).Error
			})
		},
		Rollback: func(*gorm.DB) error { return errors.New("intent promotion storage cannot be rolled back") },
	}
}
