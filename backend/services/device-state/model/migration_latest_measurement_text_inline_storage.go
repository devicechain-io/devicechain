// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"fmt"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewLatestMeasurementTextInlineStorageSchema())

// latestMeasurementTextToastTarget is the widest a latest_measurement_texts row may be before
// PostgreSQL compresses or moves its text out of line: TOAST_TUPLE_TARGET_MAIN, the most the
// toast_tuple_target storage parameter accepts on 8 KiB pages (one tuple per page).
//
// The sibling holds STRING text of up to 4096 bytes (the wire bound) per reading, and the
// writer replaces it whenever the reading's text changes. At the stock target (2032 bytes) a
// 4 KiB value is compressed — pointlessly, when the text is random — and then written as
// TOAST chunks, each with its own TOAST index entry, and the chunks of the value it replaces
// become dead TOAST rows. With this target the row (the text plus about 200 bytes of key)
// stays in the heap page: a change writes one row version and leaves one dead one, which
// heap pruning and vacuum reclaim like any other.
const latestMeasurementTextToastTarget = 8160

// NewLatestMeasurementTextInlineStorageSchema keeps the long-text sibling's values in its
// heap. It changes how the table is STORED, not what it holds, and its own snapshot resolves
// only the table name through the area's naming strategy.
//
// APPENDED, and individually re-runnable: SET overwrites the parameter, so a replay changes
// nothing. It takes a SHARE UPDATE EXCLUSIVE lock for the catalog change only, rewrites no
// rows and blocks no reads or writes. Rows already toasted keep their TOAST until their text
// next changes, when the new value is stored in the heap and the old chunks are released.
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
		return tx.Exec(fmt.Sprintf("ALTER TABLE %s SET (toast_tuple_target = %d)",
			stmt.Quote(stmt.Schema.Table), latestMeasurementTextToastTarget)).Error
	}}
}
