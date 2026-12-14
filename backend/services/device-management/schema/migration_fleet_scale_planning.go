// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"database/sql"
	"errors"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewFleetScalePlanningSchema())

type fleetScalePlanningHeader struct {
	PlanningSpec sql.NullString `gorm:"type:text"`
}

func (fleetScalePlanningHeader) TableName() string { return "fleet_operations" }

type fleetScalePlanningRuntime struct {
	VerifiedCursor sql.NullInt32
	VerifiedDigest sql.NullString `gorm:"type:text"`
	CleanupPending bool           `gorm:"not null;default:false"`
}

func (fleetScalePlanningRuntime) TableName() string { return "fleet_operation_runtime" }

// NewFleetScalePlanningSchema leaves existing plans without a spec or verification
// checkpoint. Commit each table separately so a replay never holds the header's
// DDL lock while waiting for an older writer on the runtime table.
//
// # Rolling upgrade: an old pod's cached read fails once per connection
//
// Every column added is nullable or defaulted, so a pod still on the previous release
// keeps writing both tables. What it cannot keep is a cached plan: its whole-row reads of
// both tables are gorm's `SELECT *`, pgx's statement cache prepares each once per pooled
// connection, and the first execution after this migration commits fails with "cached
// plan must not change result type" (SQLSTATE 0A000). pgx drops the statement on that
// failure, so the next execution re-prepares and succeeds. This is the failure mode
// NewDropAlarmMessageSchema records for alarms, accepted on the same terms: a periodic
// pass (driver, expiry, retention, settlement) on an old pod fails that pass and takes the
// row on the next, and a bulk-change read it serves fails once and succeeds when repeated.
// A failed read writes nothing, so nothing needs undoing.
// TestFleetExecutionV2PostgresScalePlanningCachedRead pins "once, then succeeds".
//
// This change adds no reader of the new columns, so no `SELECT *` of its own; the reader
// that adds one names its columns.
func NewFleetScalePlanningSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270219000000",
		Migrate: func(db *gorm.DB) error {
			for _, table := range []any{&fleetScalePlanningHeader{}, &fleetScalePlanningRuntime{}} {
				if err := db.Transaction(func(tx *gorm.DB) error { return tx.AutoMigrate(table) }); err != nil {
					return err
				}
			}
			return nil
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("scale planning checkpoints cannot be removed during a rolling upgrade")
		},
	}
}
