// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"slices"
	"strings"
	"testing"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The three tables the StateProcessor updates per event each get the tuning, qualified by
// the area schema, and the statement is a SET that can be replayed.
func TestProjectionStorageCoversEveryHotTable(t *testing.T) {
	stmts := projectionStorageStatements()
	require.Len(t, stmts, 3)
	for i, table := range []string{"device_states", "latest_measurements", "latest_locations"} {
		require.True(t, strings.HasPrefix(stmts[i], `ALTER TABLE "device-state".`+table+` SET (`), stmts[i])
		require.Contains(t, stmts[i], "fillfactor = 75")
		require.Contains(t, stmts[i], "autovacuum_vacuum_scale_factor = 0")
		require.Contains(t, stmts[i], "autovacuum_vacuum_threshold = 10000")
		require.Contains(t, stmts[i], "autovacuum_vacuum_cost_limit = 2000")
	}
}

func TestLatestMeasurementTextInlineStorageMigrationStatement(t *testing.T) {
	db := newSQLiteProjectionApi(t, "text-storage-ddl").RDB.Database.Session(&gorm.Session{DryRun: true})
	var statements []string
	require.NoError(t, db.Callback().Raw().Before("gorm:raw").Register("test:capture_text_storage_ddl", func(tx *gorm.DB) {
		statements = append(statements, tx.Statement.SQL.String())
	}))

	migration := NewLatestMeasurementTextInlineStorageSchema()
	require.NoError(t, migration.Migrate(db))
	require.NoError(t, migration.Migrate(db))
	require.Len(t, statements, 2)
	require.Equal(t, statements[0], statements[1])
	require.Equal(t, "ALTER TABLE `latest_measurement_texts` SET (toast_tuple_target = 8160)", statements[0])
}

// The released order through the projection text storage tuning stays fixed. The in-heap
// sibling storage change follows it. Locate the first ID so later registrations can append.
func TestProjectionStorageMigrationOrderIsPreserved(t *testing.T) {
	want := []string{
		"20261104120000", "20261106120000", "20261107120000", "20261115120000",
		"20261123120000", "20261128120000", "20261128120100", "20261128120200",
		"20261201120000",
	}
	at := slices.IndexFunc(Migrations, func(m *gormigrate.Migration) bool { return m.ID == want[0] })
	require.GreaterOrEqual(t, at, 0, "the projection storage migration is in the chain")
	require.GreaterOrEqual(t, len(Migrations)-at, len(want))
	for i, id := range want {
		require.Equal(t, id, Migrations[at+i].ID)
	}
}
