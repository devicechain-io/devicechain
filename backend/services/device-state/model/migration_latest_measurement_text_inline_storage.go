// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"fmt"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewLatestMeasurementTextInlineStorageSchema())

// NewLatestMeasurementTextInlineStorageSchema keeps the long-text sibling's values in its
// heap when they fit on a page. On stock 8 KiB pages this lets the largest STRING reading
// (4096 bytes plus row metadata) stay in the heap and avoids churning TOAST chunks when it
// changes. The migration's snapshot resolves the table name through the area's naming strategy.
//
// APPENDED, and individually re-runnable: SET overwrites the parameter, so a replay changes
// nothing. It takes a SHARE UPDATE EXCLUSIVE lock for the catalog change only, rewrites no
// rows and blocks no reads or writes. Existing rows pick up the target when their text changes.
// Pods of the previous release write no sibling rows and read them the same either way.
func NewLatestMeasurementTextInlineStorageSchema() *gormigrate.Migration {
	type latestMeasurementText struct {
		TextValue string `gorm:"type:text"`
	}
	return &gormigrate.Migration{ID: "20261201120000", Migrate: func(tx *gorm.DB) error {
		stmt := &gorm.Statement{DB: tx}
		if err := stmt.Parse(&latestMeasurementText{}); err != nil {
			return err
		}
		var blockSize int
		if err := tx.Raw("SELECT current_setting('block_size')::integer").Row().Scan(&blockSize); err != nil {
			return fmt.Errorf("read PostgreSQL block size: %w", err)
		}
		// TOAST_TUPLE_TARGET_MAIN fits one tuple on a page. Reserve 32 bytes
		// for the aligned page header and item pointer.
		target := blockSize - 32
		return tx.Exec(fmt.Sprintf("ALTER TABLE %s SET (toast_tuple_target = %d)",
			stmt.Quote(stmt.Schema.Table), target)).Error
	}}
}
