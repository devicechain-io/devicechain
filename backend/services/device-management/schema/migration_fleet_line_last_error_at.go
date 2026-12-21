// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"database/sql"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewFleetLineLastErrorAtSchema())

type fleetLineLastErrorStamp struct {
	LastErrorAt      sql.NullTime
	LastErrorAttempt sql.NullInt32
}

func (fleetLineLastErrorStamp) TableName() string { return "fleet_operation_lines" }

// NewFleetLineLastErrorAtSchema adds a retry timestamp and the attempt that recorded it.
// Both columns are nullable so older pods can still insert lines. The attempt number
// lets readers discard an obsolete timestamp when an older pod records another retry.
func NewFleetLineLastErrorAtSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270411000001",
		Migrate: func(db *gorm.DB) error {
			stamp := &fleetLineLastErrorStamp{}
			for _, column := range []string{"LastErrorAt", "LastErrorAttempt"} {
				if !db.Migrator().HasColumn(stamp, column) {
					if err := db.Migrator().AddColumn(stamp, column); err != nil {
						return err
					}
				}
			}
			return nil
		},
	}
}
