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
	"gorm.io/gorm"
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

func exportFixture(t *testing.T, instance string) *Api {
	t.Helper()
	api := newPostgresApi(t, instance)
	api.ParquetExportEnabled = true
	// A separate control store, using the rollout ledger's SQLite fixture.
	api.ParquetControl = sqlitetest.OpenMemory(t, nil)
	require.NoError(t, api.ParquetControl.Exec(`CREATE TABLE rollout_protocol_floors (instance text, area text, level integer)`).Error)
	require.NoError(t, api.ParquetControl.Exec(`INSERT INTO rollout_protocol_floors VALUES (?, 'event-management-parquet', 1)`, instance).Error)
	return api
}

func TestIntegrationParquetWriterBarrier(t *testing.T) {
	instance := freshInstance(t, "itparquetlock")
	api := exportFixture(t, instance)
	db := systemDB(api.RDB)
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

func TestIntegrationParquetCapture(t *testing.T) {
	instance := freshInstance(t, "itcapture")
	api := exportFixture(t, instance)
	ctx := core.WithTenant(t.Context(), "acme")
	db := api.RDB.DB(ctx)
	at := time.Now().UTC().Truncate(time.Microsecond)
	request := func(tenant, name string, when time.Time) *MeasurementEventCreateRequest {
		ev := pgEvent(tenant, "d", name, when, name)
		return &MeasurementEventCreateRequest{Event: ev, EntryOccurredTime: when, Name: name, Value: f64(1), Derived: name == "derived"}
	}
	old := request("acme", "before", at)
	writer := db.Begin()
	defer writer.Rollback()
	_, err := api.CreateMeasurementEvents(ctx, writer, []*MeasurementEventCreateRequest{old})
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() {
		_, err := api.SetParquetExport(ctx, time.Time{}, 0, true)
		done <- err
	}()
	waitForLockWaiter(t, connectInstance(t, instance), time.Second)
	require.NoError(t, writer.Commit().Error)
	require.NoError(t, <-done)

	var export ParquetExport
	require.NoError(t, db.Take(&export).Error)
	var before MeasurementEvent
	require.NoError(t, db.Take(&before).Error)
	require.Nil(t, before.BatchID)
	check := func(n int) []ParquetMarker {
		var markers []ParquetMarker
		require.NoError(t, db.Order("batch_id").Find(&markers).Error)
		require.Len(t, markers, n)
		return markers
	}
	check(0)
	live := request("acme", "new", at.Add(-time.Minute))
	_, err = api.CreateMeasurementEvents(ctx, db, []*MeasurementEventCreateRequest{old, live})
	require.NoError(t, err)
	first := check(1)[0]
	require.Equal(t, export.Token, first.ExportID)
	require.EqualValues(t, 1, first.Count)
	require.True(t, first.Earliest.Equal(live.EntryOccurredTime) && first.Latest.Equal(first.Earliest))
	_, err = api.CreateMeasurementEvents(ctx, db, []*MeasurementEventCreateRequest{live})
	require.NoError(t, err)
	check(1)

	_, derived, err := BuildMeasurementRows([]*MeasurementEventCreateRequest{live, request("acme", "derived", at)})
	require.NoError(t, err)
	n, err := InsertDerivedMeasurementRows(db, derived, true)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	second := check(2)[1]
	require.EqualValues(t, 1, second.Count)
	require.NotEqual(t, first.BatchID, second.BatchID)
	for name, id := range map[string]int64{"new": first.BatchID, "derived": second.BatchID} {
		var row MeasurementEvent
		require.NoError(t, db.Where("name = ?", name).Take(&row).Error)
		require.Equal(t, &id, row.BatchID)
	}

	other := core.WithTenant(t.Context(), "other")
	_, err = api.SetParquetExport(other, time.Time{}, 0, true)
	require.NoError(t, err)
	require.NoError(t, api.PersistInTx(core.WithSystemContext(t.Context()), func(tx *gorm.DB) error {
		tx, err := LockParquetTenants(tx, []string{"other", "acme", "out"})
		require.NoError(t, err)
		require.NoError(t, tx.SavePoint("plain").Error)
		write := func(tenant string) error {
			c := core.WithTenant(t.Context(), tenant)
			_, rows, err := BuildMeasurementRows([]*MeasurementEventCreateRequest{request(tenant, "group", at)})
			require.NoError(t, err)
			return api.CreateEventRows(rdb.WithPlainInsert(c), tx, &EventRows{Measurements: rows})
		}
		require.NoError(t, write("acme"))
		require.NoError(t, tx.RollbackTo("plain").Error)
		for _, tenant := range []string{"other", "acme", "out"} {
			require.NoError(t, write(tenant))
		}
		return nil
	}))
	check(3)
	var rows []MeasurementEvent
	require.NoError(t, systemDB(api.RDB).Where("name = ?", "group").Find(&rows).Error)
	require.Len(t, rows, 3)
	for _, row := range rows {
		if row.TenantId == "out" {
			require.Nil(t, row.BatchID)
			continue
		}
		var marker ParquetMarker
		tdb := api.RDB.DB(core.WithTenant(t.Context(), row.TenantId))
		require.NoError(t, tdb.Where("batch_id = ?", row.BatchID).Take(&marker).Error)
		var owner ParquetExport
		require.NoError(t, tdb.Take(&owner).Error)
		require.Equal(t, owner.Token, marker.ExportID)
		require.Equal(t, row.TenantId, marker.TenantId)
	}
}
