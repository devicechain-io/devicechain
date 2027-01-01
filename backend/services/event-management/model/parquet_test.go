// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"fmt"
	"testing"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
)

func TestParquetMigrationReplay(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, createParquetTables(db))
	require.NoError(t, db.Create(&ParquetMarker{TenantId: "t", ExportID: "a", BatchID: 1, Count: 2}).Error)
	require.NoError(t, createParquetTables(db))
	var marker ParquetMarker
	require.NoError(t, db.First(&marker).Error)
	require.EqualValues(t, 2, marker.Count)
	require.Equal(t, "20270622000401", Migrations[migrationPosition(t, NewParquetSchema().ID)].ID)
}
func TestParquetCaptureOff(t *testing.T) {
	db, mock := analyticsOwnershipDB(t)
	require.NoError(t, reconcileParquetCapture(db, false))
	require.NoError(t, mock.ExpectationsWereMet())
}

// Pin the SQL passed to DDL here and check its effects on actual compressed
// chunks in TestIntegrationParquetCapture.
func TestParquetCaptureSQL(t *testing.T) {
	require.Contains(t, parquetBegin, fmt.Sprintf("pg_advisory_xact_lock_shared(%d)", parquetWriterKey))
	require.Contains(t, parquetLookup, "BEGIN\n  IF NEW.batch_id IS NOT NULL THEN\n    RAISE EXCEPTION")
	require.NotContains(t, parquetLookup+parquetStamp, "parquet_markers")
	require.Contains(t, parquetMark, "FROM inserted_rows")
	require.Contains(t, parquetMark, "count(*)")
}
