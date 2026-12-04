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

const ShadowStorageSchemaID = "20261203120000"

type shadowClaimSnapshot struct {
	ClaimEpoch sql.NullInt64 `gorm:"type:bigint"`
}

func (shadowClaimSnapshot) TableName() string { return "intent_runtime" }

type shadowEligibilitySnapshot struct {
	BulkChangeEligible sql.NullBool
}

func (shadowEligibilitySnapshot) TableName() string { return "intent_plans" }

type shadowEvaluationEventSnapshot struct {
	ID       uint      `gorm:"primaryKey"`
	TenantID string    `gorm:"size:128;not null"`
	IntentID int64     `gorm:"not null;type:bigint"`
	At       time.Time `gorm:"not null"`
	Kind     string    `gorm:"not null;size:32"`
	Code     string    `gorm:"not null;size:96"`
	Epoch    int64     `gorm:"not null;type:bigint"`
	ClaimGen int64     `gorm:"not null;type:bigint"`
	Version  int32     `gorm:"not null"`
}

func (shadowEvaluationEventSnapshot) TableName() string { return "intent_evaluation_events" }

type shadowPruneSnapshot struct {
	IntentID    int64  `gorm:"primaryKey;autoIncrement:false;type:bigint"`
	TenantID    string `gorm:"size:128;not null"`
	DueAt       sql.NullTime
	JournalFrom sql.NullTime
}

func (shadowPruneSnapshot) TableName() string { return "intent_prune_queue" }

// NewShadowStorageSchema adds scheduling and evaluation history alongside the v1.11 tables.
// The lifecycle trigger changes only NEW, so it requires no privilege on another table.
func NewShadowStorageSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: ShadowStorageSchemaID,
		Migrate: func(db *gorm.DB) error {
			return db.Transaction(func(tx *gorm.DB) error {
				for _, col := range []struct {
					table any
					name  string
				}{
					{&shadowClaimSnapshot{}, "ClaimEpoch"},
					{&shadowEligibilitySnapshot{}, "BulkChangeEligible"},
				} {
					if !tx.Migrator().HasColumn(col.table, col.name) {
						if err := tx.Migrator().AddColumn(col.table, col.name); err != nil {
							return err
						}
					}
				}
				for _, table := range []any{&shadowEvaluationEventSnapshot{}, &shadowPruneSnapshot{}} {
					if !tx.Migrator().HasTable(table) {
						if err := tx.Migrator().CreateTable(table); err != nil {
							return err
						}
					}
				}
				for _, stmt := range []string{
					`CREATE INDEX IF NOT EXISTS idx_plan_report_time ON intent_plans (tenant_id, intent_id, evaluated_at, id)`,
					`CREATE INDEX IF NOT EXISTS idx_intent_event_time ON intent_events (tenant_id, intent_id, at, id)`,
					`CREATE INDEX IF NOT EXISTS idx_intent_event_opening ON intent_events (tenant_id, intent_id, at, id) WHERE epoch IS NOT NULL`,
					`CREATE INDEX IF NOT EXISTS idx_legacy_status_time ON intent_events (tenant_id, intent_id, epoch, at, id) WHERE kind = 'STATUS'`,
					`CREATE INDEX IF NOT EXISTS idx_eval_event_time ON intent_evaluation_events (tenant_id, intent_id, at, id)`,
					`CREATE INDEX IF NOT EXISTS idx_eval_status_time ON intent_evaluation_events (tenant_id, intent_id, epoch, at, id) WHERE kind = 'STATUS'`,
					`CREATE INDEX IF NOT EXISTS idx_eval_checkpoint ON intent_evaluation_events (tenant_id, intent_id, at, id) WHERE kind = 'STATUS'`,
					`CREATE INDEX IF NOT EXISTS idx_prune_due ON intent_prune_queue (due_at, intent_id) WHERE due_at IS NOT NULL`,
				} {
					if err := tx.Exec(stmt).Error; err != nil {
						return err
					}
				}
				if tx.Dialector.Name() != "postgres" {
					return nil
				}
				for _, stmt := range []string{
					`ALTER TABLE intents ADD COLUMN IF NOT EXISTS epoch_due_at timestamptz`,
					`CREATE OR REPLACE FUNCTION mark_intent_epoch_due() RETURNS trigger LANGUAGE plpgsql AS $$
					BEGIN
						NEW.epoch_due_at := CASE
							WHEN NEW.deleted_at IS NOT NULL OR NEW.lifecycle <> 'SHADOW' THEN NULL
							WHEN TG_OP = 'INSERT' THEN clock_timestamp()
							WHEN OLD.epoch IS DISTINCT FROM NEW.epoch OR OLD.lifecycle IS DISTINCT FROM NEW.lifecycle
								OR OLD.deleted_at IS DISTINCT FROM NEW.deleted_at THEN clock_timestamp()
							ELSE NEW.epoch_due_at
						END; RETURN NEW; END; $$`,
					`CREATE OR REPLACE TRIGGER intent_epoch_due BEFORE INSERT OR UPDATE OF epoch, lifecycle, deleted_at
					ON intents FOR EACH ROW EXECUTE FUNCTION mark_intent_epoch_due()`,
					`UPDATE intents i SET epoch_due_at = clock_timestamp()
					 WHERE i.epoch_due_at IS NULL AND i.deleted_at IS NULL AND i.lifecycle = 'SHADOW'
					   AND NOT EXISTS (SELECT 1 FROM intent_runtime r WHERE r.intent_id = i.id
					       AND r.tenant_id = i.tenant_id AND COALESCE(r.claim_epoch, r.status_epoch) = i.epoch)`,
					`CREATE INDEX IF NOT EXISTS idx_intent_epoch_due ON intents (epoch_due_at, id) WHERE epoch_due_at IS NOT NULL`,
					`CREATE INDEX IF NOT EXISTS idx_intent_runtime_queue ON intent_runtime
						((GREATEST(COALESCE(next_due_at, TIMESTAMPTZ '2000-01-01 00:00:00+00'),
						           COALESCE(claim_until, TIMESTAMPTZ '2000-01-01 00:00:00+00'))), intent_id)
						WHERE claim_epoch IS NOT NULL OR next_due_at IS NOT NULL OR claim_until IS NOT NULL`,
					`INSERT INTO intent_prune_queue (tenant_id, intent_id, due_at)
					 SELECT tenant_id, intent_id, clock_timestamp() FROM intent_plans GROUP BY tenant_id, intent_id
					 ON CONFLICT (intent_id) DO NOTHING`,
				} {
					if err := tx.Exec(stmt).Error; err != nil {
						return err
					}
				}
				return nil
			})
		},
		Rollback: func(*gorm.DB) error { return errors.New("shadow evaluation storage cannot be rolled back") },
	}
}
