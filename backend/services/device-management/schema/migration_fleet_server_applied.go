// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"database/sql"
	"errors"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewFleetServerAppliedSchema())

type fleetServerAppliedLine struct {
	Posting    string
	Settlement sql.NullString `gorm:"check:chk_fleet_operation_lines_settlement,settlement IS NULL OR (posting = 'POSTED' AND settlement IN ('CONFIRMED','FAILED','SUPERSEDED','AMBIGUOUS','RESOLVED_CONFIRMED','RESOLVED_FAILED','SERVER_APPLIED'))"`
}

func (fleetServerAppliedLine) TableName() string { return "fleet_operation_lines" }

const (
	fleetServerAppliedCheck     = "chk_fleet_operation_lines_settlement"
	fleetServerAppliedCheckExpr = "settlement IS NULL OR (posting = 'POSTED' AND settlement IN ('CONFIRMED','FAILED','SUPERSEDED','AMBIGUOUS','RESOLVED_CONFIRMED','RESOLVED_FAILED','SERVER_APPLIED'))"
)

// NewFleetServerAppliedSchema expands the verdict vocabulary.
//
// On PostgreSQL the swap is one ALTER that drops the old check and adds the new one NOT VALID,
// so no moment is left without a check and the ACCESS EXCLUSIVE lock it takes covers no scan.
// The scan is the VALIDATE that follows, in its own transaction, under SHARE UPDATE EXCLUSIVE:
// journal reads and line writes carry on while it reads a large retained journal. Every row
// already satisfies the wider check, and new rows are checked from the swap on. Both
// statements are re-runnable, and a validated check is stored exactly as one added validated.
func NewFleetServerAppliedSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270216000000",
		Migrate: func(db *gorm.DB) error {
			if db.Dialector.Name() != "postgres" {
				return db.Transaction(func(tx *gorm.DB) error {
					snapshot := &fleetServerAppliedLine{}
					if err := tx.Migrator().DropConstraint(snapshot, fleetServerAppliedCheck); err != nil {
						return err
					}
					return tx.Migrator().CreateConstraint(snapshot, fleetServerAppliedCheck)
				})
			}
			const table = `"device-management".fleet_operation_lines`
			if err := db.Exec(`ALTER TABLE ` + table + ` DROP CONSTRAINT IF EXISTS ` + fleetServerAppliedCheck +
				`, ADD CONSTRAINT ` + fleetServerAppliedCheck + ` CHECK (` + fleetServerAppliedCheckExpr + `) NOT VALID`).Error; err != nil {
				return err
			}
			return db.Exec(`ALTER TABLE ` + table + ` VALIDATE CONSTRAINT ` + fleetServerAppliedCheck).Error
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("server-applied verdicts cannot be removed during a rolling upgrade")
		},
	}
}
