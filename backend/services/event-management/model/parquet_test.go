// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"fmt"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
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
	require.Contains(t, parquetLookup, "BEGIN\n  NEW.batch_id := NULL;")
	require.NotContains(t, parquetLookup+parquetStamp, "IF NEW.batch_id")
	require.NotContains(t, parquetLookup+parquetStamp, "parquet_markers")
	require.Contains(t, parquetMark, "FROM inserted_rows")
	require.Contains(t, parquetMark, "count(*)")
}

func TestParquetEnrollmentRequiresCapture(t *testing.T) {
	db, mock := analyticsOwnershipDB(t)
	api := NewApi(&rdb.RdbManager{Database: db})
	ctx := core.WithTenant(t.Context(), "acme")
	_, err := api.SetParquetExport(ctx, time.Time{}, 0, true)
	require.ErrorIs(t, err, ErrParquetDisabled)
	api.ParquetExportEnabled = true
	for _, installed := range []bool{false, true} {
		mock.ExpectBegin()
		mock.ExpectExec("SET LOCAL lock_timeout").WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec("LOCK TABLE .*parquet_exports IN SHARE ROW EXCLUSIVE MODE$").WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec("SELECT pg_advisory_xact_lock").WithArgs(parquetWriterKey).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery("pg_catalog.pg_trigger").WillReturnRows(sqlmock.NewRows([]string{"ready"}).AddRow(installed))
		if installed {
			mock.ExpectQuery("FROM .*parquet_exports").WillReturnRows(sqlmock.NewRows([]string{"tenant_id"}))
			mock.ExpectQuery("FROM .*purged_tenants").WillReturnRows(sqlmock.NewRows([]string{"token"}))
			mock.ExpectQuery("FROM .*parquet_jobs").WillReturnRows(sqlmock.NewRows([]string{"tenant_id"}))
			mock.ExpectQuery("FROM .*parquet_destinations").WillReturnRows(sqlmock.NewRows(
				[]string{"destination_id", "generation", "probed_generation"}).AddRow("dest", 1, 1))
			mock.ExpectQuery("clock_timestamp").WillReturnRows(sqlmock.NewRows([]string{"now"}).AddRow(time.Now()))
			mock.ExpectExec("INSERT INTO .*parquet_jobs").WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectExec("INSERT INTO .*parquet_exports").WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()
		} else {
			mock.ExpectRollback()
		}
		export, err := api.SetParquetExport(ctx, time.Time{}, 0, true)
		if installed {
			require.NoError(t, err)
			require.True(t, export.Enabled)
			require.NotEmpty(t, export.Token)
		} else {
			require.ErrorIs(t, err, ErrParquetCapture)
		}
		require.NoError(t, mock.ExpectationsWereMet())
	}
}
