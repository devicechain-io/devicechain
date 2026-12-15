// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"database/sql"
	"errors"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewFleetPostClaimsSchema())

type fleetPostHeader struct {
	ClaimsRequired sql.NullBool
}

func (fleetPostHeader) TableName() string { return "fleet_operations" }

type fleetPostLine struct {
	ClaimVerdict sql.NullString `gorm:"type:text"`
}

func (fleetPostLine) TableName() string { return "fleet_operation_lines" }

// Older writers omit both columns. Release the header DDL lock before
// waiting for lines, and allow replay after either table commits.
func NewFleetPostClaimsSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270311000003",
		Migrate: func(db *gorm.DB) error {
			for _, table := range []any{&fleetPostHeader{}, &fleetPostLine{}} {
				if err := db.Transaction(func(tx *gorm.DB) error { return tx.AutoMigrate(table) }); err != nil {
					return err
				}
			}
			return nil
		},
		Rollback: func(*gorm.DB) error {
			return errors.New("fleet claims evidence cannot be removed during a rolling upgrade")
		},
	}
}
