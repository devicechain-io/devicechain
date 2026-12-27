// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"database/sql"

	"github.com/devicechain-io/dc-microservice/rdb"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// The four tables' own snapshots of the columns this migration adds.
type rolloutScheduleColumns struct {
	StartAt    sql.NullTime
	WindowPlan sql.NullString `gorm:"type:text"`
}

func (rolloutScheduleColumns) TableName() string { return "update_rollouts" }

type rolloutTargetScheduleColumns struct {
	NotBefore sql.NullTime
}

func (rolloutTargetScheduleColumns) TableName() string { return "update_rollout_targets" }

type assignmentScheduleColumns struct {
	InstallWindow sql.NullString `gorm:"type:text"`
	WindowDueAt   sql.NullTime
}

func (assignmentScheduleColumns) TableName() string { return "update_assignments" }

type attemptScheduleColumns struct {
	WindowHoldUntil sql.NullTime
}

func (attemptScheduleColumns) TableName() string { return "update_attempts" }

// Finds the rollouts of an assignment that is due, so a stopped rollout makes no offer.
const targetAssignmentIndex = `CREATE INDEX IF NOT EXISTS ix_update_rollout_targets_assignment ON `

const assignmentWindowDueIndex = `CREATE INDEX IF NOT EXISTS ix_update_assignments_window_due ON `

// Start time and maintenance window of a rollout. Every column is nullable, so pods of the previous
// release keep writing these tables during a rolling upgrade, and NULL reads as "no window". Each
// table is altered on its own under the lock ladder, so a replay finishes what is missing.
var _ = MigrationChain.Register(&gormigrate.Migration{
	ID: "20270601000131",
	Migrate: func(db *gorm.DB) error {
		if db.Dialector.Name() == "postgres" {
			for _, t := range []struct{ table, columns, index string }{
				{"update_rollouts", "ADD COLUMN IF NOT EXISTS start_at timestamptz, ADD COLUMN IF NOT EXISTS window_plan text", ""},
				{"update_rollout_targets", "ADD COLUMN IF NOT EXISTS not_before timestamptz",
					targetAssignmentIndex + `"update-management".update_rollout_targets (assignment_id) WHERE assignment_id IS NOT NULL`},
				{"update_assignments", "ADD COLUMN IF NOT EXISTS install_window text, ADD COLUMN IF NOT EXISTS window_due_at timestamptz",
					assignmentWindowDueIndex + `"update-management".update_assignments (window_due_at) WHERE window_due_at IS NOT NULL`},
				{"update_attempts", "ADD COLUMN IF NOT EXISTS window_hold_until timestamptz", ""},
			} {
				table := `"update-management".` + t.table
				err := rdb.AlterBusyTables(db.Statement.Context, db, rdb.ShareRowExclusive, []string{table}, func(tx *gorm.DB) error {
					if err := tx.Exec("ALTER TABLE " + table + " " + t.columns).Error; err != nil || t.index == "" {
						return err
					}
					return tx.Exec(t.index).Error
				})
				if err != nil {
					return err
				}
			}
			return nil
		}
		for _, c := range []struct {
			model  any
			fields []string
		}{
			{&rolloutScheduleColumns{}, []string{"StartAt", "WindowPlan"}},
			{&rolloutTargetScheduleColumns{}, []string{"NotBefore"}},
			{&assignmentScheduleColumns{}, []string{"InstallWindow", "WindowDueAt"}},
			{&attemptScheduleColumns{}, []string{"WindowHoldUntil"}},
		} {
			for _, field := range c.fields {
				if !db.Migrator().HasColumn(c.model, field) {
					if err := db.Migrator().AddColumn(c.model, field); err != nil {
						return err
					}
				}
			}
		}
		if err := db.Exec(targetAssignmentIndex + "update_rollout_targets (assignment_id) WHERE assignment_id IS NOT NULL").Error; err != nil {
			return err
		}
		return db.Exec(assignmentWindowDueIndex + "update_assignments (window_due_at) WHERE window_due_at IS NOT NULL").Error
	},
})
