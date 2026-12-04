// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"database/sql"
	"errors"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// IntentStatusEpochSchemaID is NewIntentStatusEpochSchema's frozen ID.
const IntentStatusEpochSchemaID = "20261201120000"

// intentRuntimeStatusEpochSnapshot is THIS migration's own shape of intent_runtime: the key and
// the one column it adds. It is not the live model.IntentRuntime and must never be replaced by it
// (see migration_intents.go).
type intentRuntimeStatusEpochSnapshot struct {
	IntentId int64 `gorm:"primaryKey;autoIncrement:false;type:bigint"`
	// StatusEpoch is the intent epoch the row's status was computed in. NULL is "not recorded":
	// a row no evaluation has completed on, or one whose status a pod of an earlier build wrote.
	StatusEpoch sql.NullInt64 `gorm:"type:bigint"`
}

func (intentRuntimeStatusEpochSnapshot) TableName() string { return "intent_runtime" }

// NewIntentStatusEpochSchema adds intent_runtime.status_epoch. It is APPENDED after the reconciler
// migration.
//
// The column is NULLABLE with no default, on purpose: a pod of the earlier build, still running
// during a rolling upgrade, creates and updates runtime rows without naming it, and those writes
// must go on succeeding. NULL then reads as "the epoch of this status is not known", which the
// status reader serves as no status, never as the current epoch.
//
// Re-runnability: the column is added only when absent, and nothing is backfilled or seeded.
//
// intent_runtime's grants are table-wide (grants.go), so the column needs no entry there.
func NewIntentStatusEpochSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: IntentStatusEpochSchemaID,
		Migrate: func(tx *gorm.DB) error {
			if tx.Migrator().HasColumn(&intentRuntimeStatusEpochSnapshot{}, "StatusEpoch") {
				return nil
			}
			return tx.Migrator().AddColumn(&intentRuntimeStatusEpochSnapshot{}, "StatusEpoch")
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("the status epoch column cannot be rolled back: a pod of this build writes it with every status")
		},
	}
}
