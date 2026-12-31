// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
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

func TestParquetTenantLock(t *testing.T) {
	db, mock := analyticsOwnershipDB(t)
	api := NewApi(&rdb.RdbManager{Database: db, Microservice: &core.Microservice{InstanceId: "demo"}})
	api.ParquetExportEnabled = true
	busy := errors.New("shared writer")
	mock.ExpectBegin()
	mock.ExpectExec(`SELECT pg_advisory_xact_lock\(`).
		WithArgs(rdb.AdvisoryLockKey("event-management/export/tenant/acme")).WillReturnError(busy)
	mock.ExpectRollback()
	_, err := api.SetParquetExport(core.WithTenant(t.Context(), "acme"), time.Time{}, 0, true)
	require.ErrorIs(t, err, busy)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestParquetOldWriter(t *testing.T) {
	db, mock := analyticsOwnershipDB(t)
	api := NewApi(&rdb.RdbManager{Database: db, Microservice: &core.Microservice{InstanceId: "demo"}})
	ctx := core.WithTenant(t.Context(), "acme")
	_, err := api.SetParquetExport(ctx, time.Time{}, 0, true)
	require.ErrorIs(t, err, ErrParquetDisabled)
	api.ParquetExportEnabled = true
	api.ParquetControl = db
	for _, state := range []struct {
		level int64
		epoch int64
	}{
		{0, 0}, // a legacy writer blocks the first raise
		{1, 4}, // another raise is pending
		{1, 0}, // committed, with no pending transition
	} {
		mock.ExpectBegin()
		mock.ExpectExec("SELECT pg_advisory_xact_lock").WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery("dc_rollout_fence.read_floor_state").WithArgs("demo").
			WillReturnRows(sqlmock.NewRows([]string{"area", "level", "epoch"}).
				AddRow("event-management-parquet", state.level, state.epoch).AddRow("event-management", 2, 0))
		allowed := state.level == 1 && state.epoch == 0
		if allowed {
			mock.ExpectQuery("FROM .*parquet_exports").WillReturnRows(sqlmock.NewRows([]string{"tenant_id"}))
			mock.ExpectExec("LOCK TABLE").WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectQuery("FROM .*purged_tenants").WillReturnRows(sqlmock.NewRows([]string{"token"}))
			mock.ExpectQuery("clock_timestamp").WillReturnRows(sqlmock.NewRows([]string{"now"}).AddRow(time.Now()))
			mock.ExpectExec("INSERT INTO .*parquet_exports").WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectCommit()
		} else {
			mock.ExpectRollback()
		}
		export, err := api.SetParquetExport(ctx, time.Time{}, 0, true)
		if allowed {
			require.NoError(t, err)
			require.True(t, export.Enabled)
			require.NotEmpty(t, export.Token)
		} else {
			require.ErrorIs(t, err, ErrParquetWriterFloor)
		}
		require.NoError(t, mock.ExpectationsWereMet())
	}
}
