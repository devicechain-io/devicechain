// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestIntegrationParquetCompressedPage(t *testing.T) {
	api := newPostgresApi(t, freshInstance(t, "itread"))
	db := systemDB(api.RDB)
	ctx := core.WithTenant(t.Context(), "t")
	at := time.Date(2026, 1, 5, 12, 0, 0, 123000, time.UTC)
	require.NoError(t, db.Exec(`INSERT INTO "event-management".measurement_events
		(tenant_id, occurred_time, payload_id, event_id, device_token, event_type, name, value, batch_id)
		SELECT CASE WHEN i = 0 THEN 'other' ELSE 't' END, ?, int4send(i), int4send(i), 'device',
			1, 'x', 999999999999.99999999, CASE WHEN i < 3 THEN 1 ELSE 2 END
		FROM generate_series(0, 5000) i`, at).Error)
	compressAllBut(t, db, "measurement_events", 0)
	chunks, err := api.MeasurementChunks(ctx)
	require.NoError(t, err)
	w, err := PlanWindows([]ParquetMarker{{TenantId: "t", BatchID: 1, Earliest: at, Latest: at}}, chunks)
	require.NoError(t, err)
	require.Len(t, w, 1)

	// Explain the actual bound statements on the same connection and snapshot.
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:plan", func(tx *gorm.DB) {
		q := tx.Statement.SQL.String()
		if !strings.Contains(q, "measurement_events") {
			return
		}
		rows, err := tx.Statement.ConnPool.QueryContext(ctx, "EXPLAIN (ANALYZE, BUFFERS) "+q, tx.Statement.Vars...)
		require.NoError(t, err)
		defer rows.Close()
		for rows.Next() {
			var line string
			require.NoError(t, rows.Scan(&line))
			t.Log(line)
		}
		require.NoError(t, rows.Err())
	}))
	var after *MeasurementKey
	for _, id := range []byte{1, 2} {
		page, err := api.ReadMeasurementPage(ctx, w[0], after, 1, 1024)
		require.NoError(t, err)
		require.Len(t, page, 1)
		require.Equal(t, []byte{0, 0, 0, id}, page[0].PayloadID)
		require.Equal(t, wideReading, *page[0].Value)
		after = &page[0].MeasurementKey
	}
	page, err := api.ReadMeasurementPage(ctx, w[0], after, 1, 1024)
	require.NoError(t, err)
	require.Empty(t, page)
}

func TestIntegrationParquetStatementTimeout(t *testing.T) {
	api := newPostgresApi(t, freshInstance(t, "itreadlock"))
	lock := systemDB(api.RDB).Begin()
	defer lock.Rollback()
	require.NoError(t, lock.Exec(`LOCK TABLE ONLY "event-management".measurement_events IN ACCESS EXCLUSIVE MODE`).Error)
	at := time.Now().UTC().Truncate(time.Microsecond)
	w, err := PlanWindows([]ParquetMarker{{TenantId: "t", BatchID: 1, Earliest: at, Latest: at}},
		[]ChunkRange{{at, at.Add(time.Hour)}})
	require.NoError(t, err)
	page, err := api.ReadMeasurementPage(core.WithTenant(t.Context(), "t"), w[0], nil, 1, 1024)
	require.ErrorIs(t, err, ErrMeasurementTimeout)
	require.Nil(t, page)
}
