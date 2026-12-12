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

// NewFleetServerAppliedSchema expands the verdict vocabulary. Both DDL statements
// share a transaction so a failed attempt leaves the previous constraint in place.
func NewFleetServerAppliedSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270216000000",
		Migrate: func(db *gorm.DB) error {
			return db.Transaction(func(tx *gorm.DB) error {
				const check = "chk_fleet_operation_lines_settlement"
				snapshot := &fleetServerAppliedLine{}
				if err := tx.Migrator().DropConstraint(snapshot, check); err != nil {
					return err
				}
				return tx.Migrator().CreateConstraint(snapshot, check)
			})
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("server-applied verdicts cannot be removed during a rolling upgrade")
		},
	}
}
