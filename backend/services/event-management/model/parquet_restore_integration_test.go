// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"os"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

// The two halves of the restore check. A script runs pg_dump and pg_restore between them, so
// neither runs without the database it names.
func TestIntegrationParquetRestoreSeed(t *testing.T) {
	name := os.Getenv("DC_PQ_RESTORE_SEED")
	if name == "" {
		t.Skip("DC_PQ_RESTORE_SEED names the database to seed")
	}
	mgr := newPostgresManager(t, name)
	api, db := NewApi(mgr), systemDB(mgr)
	api.ParquetExportEnabled = true
	if os.Getenv("DC_PQ_SCHEMA_ONLY") == "" {
		// Older readings, stored before the switch: no batch.
		_, err := api.CreateMeasurementEvent(core.WithTenant(t.Context(), "acme"), parquetReading("acme", 0))
		require.NoError(t, err)
	}
	require.NoError(t, ApplyDataLifecyclePolicies(t.Context(), mgr, DataLifecyclePolicy{ParquetExportEnabled: true, ChunkIntervalHours: 24, CompressAfterDays: 7}))
	if os.Getenv("DC_PQ_SCHEMA_ONLY") != "" {
		return
	}
	for _, tenant := range []string{"acme", "beta"} {
		probedDestination(t, db, tenant)
		_, err := api.SetParquetExport(core.WithTenant(t.Context(), tenant), time.Time{}, 0, true)
		require.NoError(t, err)
	}
	for _, tenant := range []string{"acme", "beta", "other"} {
		for batch := range 20 {
			var reqs []*MeasurementEventCreateRequest
			for i := range 23 {
				reqs = append(reqs, parquetReading(tenant, 1+batch*23+i))
			}
			_, err := api.CreateMeasurementEvents(core.WithTenant(t.Context(), tenant), api.RDB.DB(core.WithTenant(t.Context(), tenant)), reqs)
			require.NoError(t, err)
		}
	}
	compressAllBut(t, db, "measurement_events", 5)
}

// The service starts on the restored database: its migrations and reconcile run, then it writes.
func TestIntegrationParquetRestoreStart(t *testing.T) {
	name := os.Getenv("DC_PQ_RESTORE_START")
	if name == "" {
		t.Skip("DC_PQ_RESTORE_START names the restored database")
	}
	mgr := newPostgresManager(t, name)
	api, db := NewApi(mgr), systemDB(mgr)
	require.NoError(t, requireParquetCapture(db), "the triggers as restored, before any repair")
	require.NoError(t, ApplyDataLifecyclePolicies(t.Context(), mgr, DataLifecyclePolicy{ParquetExportEnabled: true, ChunkIntervalHours: 24, CompressAfterDays: 7}))
	var before, last int64
	require.NoError(t, db.Raw(`SELECT count(*), coalesce(max(batch_id), 0) FROM "event-management".parquet_markers WHERE tenant_id = 'acme'`).Row().Scan(&before, &last))
	// An old compressed chunk, a recent one and a new one.
	reqs := []*MeasurementEventCreateRequest{parquetReading("acme", 2), parquetReading("acme", 1000), parquetReading("acme", 9000)}
	reqs[0].EntryOccurredTime = reqs[0].EntryOccurredTime.Add(time.Second)
	_, err := api.CreateMeasurementEvents(core.WithTenant(t.Context(), "acme"), api.RDB.DB(core.WithTenant(t.Context(), "acme")), reqs)
	require.NoError(t, err)
	var after, count, batch int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM "event-management".parquet_markers WHERE tenant_id = 'acme'`).Scan(&after).Error)
	require.Equal(t, before+1, after)
	require.NoError(t, db.Raw(`SELECT batch_id, count FROM "event-management".parquet_markers WHERE tenant_id = 'acme' ORDER BY batch_id DESC LIMIT 1`).Row().Scan(&batch, &count))
	require.Greater(t, batch, last, "the batch sequence goes on after the restored batches")
	require.EqualValues(t, 3, count)
}
