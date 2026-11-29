// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"fmt"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

// Frozen storage settings, independent of earlier migrations and live models.
// SET overwrites the options on replay; no table rewrite or backfill is performed.
func NewProjectionTextStorageSchema() *gormigrate.Migration {
	const toast = "toast.autovacuum_vacuum_scale_factor = 0, toast.autovacuum_vacuum_threshold = 1000, toast.autovacuum_vacuum_cost_limit = 2000"
	const heap = "fillfactor = 75, autovacuum_vacuum_scale_factor = 0, autovacuum_vacuum_threshold = 10000, autovacuum_vacuum_cost_limit = 2000, autovacuum_analyze_scale_factor = 0.02, autovacuum_analyze_threshold = 10000"
	// These local snapshots resolve only the two touched tables through the area's
	// naming strategy. Neither the baseline nor a live struct can retarget the DDL.
	type latestMeasurement struct {
		TextValue *string `gorm:"type:text"`
	}
	type latestMeasurementText struct {
		TextValue string `gorm:"type:text"`
	}
	return &gormigrate.Migration{ID: "20261128120200", Migrate: func(tx *gorm.DB) error {
		for _, table := range []struct {
			model   any
			options string
		}{{&latestMeasurement{}, toast}, {&latestMeasurementText{}, heap + ", " + toast}} {
			stmt := &gorm.Statement{DB: tx}
			if err := stmt.Parse(table.model); err != nil {
				return err
			}
			if err := tx.Exec(fmt.Sprintf("ALTER TABLE %s SET (%s)", stmt.Quote(stmt.Schema.Table), table.options)).Error; err != nil {
				return err
			}
		}
		return nil
	}}
}
