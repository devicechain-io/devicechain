// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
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
func TestParquetTenantPurge(t *testing.T) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, createParquetTables(db))
	require.NoError(t, NewParquetLifecycleSchema().Migrate(db))
	for _, tenant := range []string{"gone", "kept"} {
		require.NoError(t, db.Create(&ParquetExport{TenantId: tenant, Token: "x"}).Error)
		require.NoError(t, db.Create(&ParquetMarker{TenantId: tenant, ExportID: "x", BatchID: 1, Count: 1}).Error)
	}
	plan := &tenantpurge.Plan{}
	for _, name := range []string{"parquet_exports", "parquet_markers"} {
		require.True(t, db.Migrator().HasColumn(name, "tenant_id"))
		plan.Entries = append(plan.Entries, tenantpurge.Entry{
			Table: tenantpurge.Table{Schema: "main", Name: name}, Class: tenantpurge.ClassDirect, Column: "tenant_id",
		})
	}
	result, err := tenantpurge.Sweep(t.Context(), db, plan, "gone", time.Now(), nil)
	require.NoError(t, err)
	require.EqualValues(t, 2, result.Rows)
	var markers []ParquetMarker
	require.NoError(t, db.Find(&markers).Error)
	require.Len(t, markers, 1)
	require.Equal(t, "kept", markers[0].TenantId)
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
