// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"fmt"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"github.com/jackc/pgx/v5"
	"gorm.io/gorm"
)

// NewMinuteRollupChunkSchema gives new minute materialization chunks the same
// seven-day interval as the hourly level. Reapplying the setting leaves existing
// chunks and the view used by older pods untouched.
func NewMinuteRollupChunkSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270218000000",
		Migrate: func(tx *gorm.DB) error {
			var mat struct{ Schema, Name string }
			err := tx.Raw(`SELECT materialization_hypertable_schema, materialization_hypertable_name
				FROM timescaledb_information.continuous_aggregates
				WHERE view_schema = 'event-management' AND view_name = 'measurement_rollups'`).
				Row().Scan(&mat.Schema, &mat.Name)
			if err != nil {
				return fmt.Errorf("resolve measurement_rollups materialization: %w", err)
			}
			table := pgx.Identifier{mat.Schema, mat.Name}.Sanitize()
			if err := tx.Exec(`SELECT set_chunk_time_interval(?::regclass, INTERVAL '7 days')`, table).Error; err != nil {
				return fmt.Errorf("set the measurement_rollups chunk interval: %w", err)
			}
			return nil
		},
	}
}

var _ = MigrationChain.Register(NewMinuteRollupChunkSchema())
