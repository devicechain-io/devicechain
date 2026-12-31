// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
)

func TestIntegrationParquetMigrationReplay(t *testing.T) {
	m := NewParquetSchema()
	mgr := newPostgresManagerWith(t, freshInstance(t, "itparquet"), migrationsBefore(t, m.ID))
	db := systemDB(mgr)
	twoChunkSeed(t, db)
	compressAllBut(t, db, "measurement_events", 1)
	for range 2 {
		require.NoError(t, m.Migrate(db))
	}
	var rows int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM "event-management".measurement_events WHERE batch_id IS NULL`).Scan(&rows).Error)
	require.EqualValues(t, 4, rows)
	require.NoError(t, db.Raw(`SELECT sum(count_value) FROM "event-management".measurement_rollups`).Scan(&rows).Error)
	require.EqualValues(t, 4, rows)
	require.NoError(t, db.Exec(`SELECT nextval('"event-management".export_batch_seq')`).Error)

	plan, err := tenantpurge.Classify(db.Statement.Context, db)
	require.NoError(t, err)
	for _, name := range []string{"parquet_exports", "parquet_markers"} {
		require.Contains(t, plan.OfClass(tenantpurge.ClassDirect), tenantpurge.Entry{
			Table: tenantpurge.Table{Schema: "event-management", Name: name}, Class: tenantpurge.ClassDirect, Column: "tenant_id",
		})
	}
}

func TestIntegrationParquetWriterBarrier(t *testing.T) {
	instance := freshInstance(t, "itparquetlock")
	api := newPostgresApi(t, instance)
	api.ParquetExportEnabled = true
	db := systemDB(api.RDB)
	// A separate control store, using the rollout ledger's SQLite fixture.
	api.ParquetControl = sqlitetest.OpenMemory(t, nil)
	require.NoError(t, api.ParquetControl.Exec(`CREATE TABLE rollout_protocol_floors (instance text, area text, level integer)`).Error)
	require.NoError(t, api.ParquetControl.Exec(`INSERT INTO rollout_protocol_floors VALUES (?, 'event-management-parquet', 1)`, instance).Error)
	ctx := core.WithTenant(t.Context(), "acme")
	writer := db.Begin()
	require.NoError(t, writer.Error)
	defer writer.Rollback()
	key := rdb.AdvisoryLockKey("event-management/export/tenant/acme")
	require.NoError(t, writer.Exec("SELECT pg_advisory_xact_lock_shared(?)", key).Error)
	done := make(chan error, 1)
	go func() {
		_, err := api.SetParquetExport(ctx, time.Time{}, 0, true)
		done <- err
	}()
	waitForLockWaiter(t, connectInstance(t, instance), time.Second)
	var n int64
	require.NoError(t, db.Model(&ParquetExport{}).Count(&n).Error)
	require.Zero(t, n)
	require.NoError(t, writer.Commit().Error)
	require.NoError(t, <-done)
	var first ParquetExport
	require.NoError(t, api.RDB.DB(ctx).First(&first).Error)
	require.True(t, first.Enabled)
	require.False(t, first.CoverageStart.IsZero())
	require.EqualValues(t, 1, first.Revision)
	_, err := api.SetParquetExport(ctx, first.Incarnation, 0, false)
	require.ErrorIs(t, err, ErrParquetRevision)
	off, err := api.SetParquetExport(ctx, first.Incarnation, first.Revision, false)
	require.NoError(t, err)
	require.False(t, off.Enabled)
	require.EqualValues(t, 2, off.Revision)
	next, err := api.SetParquetExport(ctx, off.Incarnation, off.Revision, true)
	require.NoError(t, err)
	require.NotEqual(t, first.Token, next.Token)
	require.EqualValues(t, 3, next.Revision)
}
