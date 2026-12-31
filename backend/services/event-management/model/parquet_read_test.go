// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestParquetSparseChunks(t *testing.T) {
	day := time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC)
	us := time.Microsecond
	markers := []ParquetMarker{
		{BatchID: 1, Earliest: day.Add(100 * time.Hour), Latest: day.Add(100 * time.Hour)},
		{BatchID: 2, Earliest: day.Add(-time.Hour), Latest: day},
		{BatchID: 3, Earliest: day.Add(-us), Latest: day.Add(25 * time.Hour)},
	}
	got, err := PlanWindows(markers, []ChunkRange{
		{day.Add(2 * time.Hour), day.Add(200 * time.Hour)},
		{day.Add(-time.Hour), day.Add(time.Hour)},
	})
	require.NoError(t, err)
	require.Len(t, got, 5)
	for i, want := range []ChunkRange{
		{day.Add(-time.Hour), day},
		{day, day.Add(time.Hour)},
		{day.Add(2 * time.Hour), day.Add(24 * time.Hour)},
		{day.Add(24 * time.Hour), day.Add(25*time.Hour + us)},
		{day.Add(100 * time.Hour), day.Add(100*time.Hour + us)},
	} {
		require.Equal(t, want, got[i].ChunkRange)
	}
	require.Equal(t, []int64{3}, got[2].batches())
	left, right, ok := got[1].Halve(nil)
	require.True(t, ok)
	require.Equal(t, left.End, right.Start)
	require.Equal(t, []int64{3}, right.batches())
	_, _, ok = got[4].Halve(nil)
	require.False(t, ok)
}

func TestParquetLastMicrosecond(t *testing.T) {
	at := time.Unix(1, 1000).UTC()
	w, err := PlanWindows([]ParquetMarker{{Earliest: at, Latest: at}}, []ChunkRange{{at, at.Add(time.Hour)}})
	require.NoError(t, err)
	require.Len(t, w, 1)
	require.Equal(t, at.Add(time.Microsecond), w[0].End)
}

const wideReading = "999999999999.99999999"

// Exercise both SQL passes in the gate. SQLite NUMERIC affinity would round
// the fixture before the reader sees it. The tagged test uses numeric(20,8).
func parquetFixture(t *testing.T) (*Api, MeasurementWindow) {
	db := sqlitetest.OpenMemory(t, nil)
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:octets", func(tx *gorm.DB) {
		for i, col := range tx.Statement.Selects {
			tx.Statement.Selects[i] = strings.ReplaceAll(col, "octet_length", "length")
		}
	}))
	require.NoError(t, db.Exec(`CREATE TABLE measurement_events (tenant_id text, occurred_time datetime,
		payload_id blob, event_id blob, event_type integer, device_token text, name text, value text,
		text_value text, classifier integer, unit text, data_type text, batch_id integer)`).Error)
	at := time.Unix(50, 0).UTC()
	for _, r := range []struct {
		tenant string
		key    byte
		batch  int
	}{{"t", 2, 1}, {"t", 1, rdb.KeyBatchSize + 1}, {"t", 3, 9001}, {"other", 4, 1}} {
		require.NoError(t, db.Exec(`INSERT INTO measurement_events VALUES (?, ?, ?, ?, 1, 'd', 'x', ?,
			NULL, NULL, NULL, NULL, ?)`, r.tenant, at, []byte{r.key}, []byte{5}, wideReading, r.batch).Error)
	}
	w := MeasurementWindow{ChunkRange: ChunkRange{at, at.Add(time.Second)}, tenant: "t"}
	for i := 1; i <= rdb.KeyBatchSize+1; i++ {
		w.markers = append(w.markers, ParquetMarker{TenantId: "t", BatchID: int64(i), Earliest: at, Latest: at})
	}
	return NewApi(&rdb.RdbManager{Database: db}), w
}

func TestParquetSeekTie(t *testing.T) {
	api, w := parquetFixture(t)
	ctx := core.WithTenant(t.Context(), "t")
	first, err := api.ReadMeasurementPage(ctx, w, nil, 1, 1024)
	require.NoError(t, err)
	require.Len(t, first, 1)
	require.Equal(t, []byte{1}, first[0].PayloadID)
	next, err := api.ReadMeasurementPage(ctx, w, &first[0].MeasurementKey, 1, 1024)
	require.NoError(t, err)
	require.Len(t, next, 1)
	require.Equal(t, []byte{2}, next[0].PayloadID)
}

func TestParquetExactBatches(t *testing.T) {
	api, w := parquetFixture(t)
	page, err := api.ReadMeasurementPage(core.WithTenant(t.Context(), "t"), w, nil, 10, 1024)
	require.NoError(t, err)
	require.Len(t, page, 2)
	require.EqualValues(t, rdb.KeyBatchSize+1, page[0].BatchID)
	require.EqualValues(t, 1, page[1].BatchID)
}

func TestParquetTenantPredicate(t *testing.T) {
	api, w := parquetFixture(t)
	page, err := api.ReadMeasurementPage(core.WithTenant(t.Context(), "t"), w, nil, 10, 1024)
	require.NoError(t, err)
	for _, row := range page {
		require.Equal(t, "t", row.TenantID)
	}
	_, err = api.ReadMeasurementPage(core.WithTenant(t.Context(), "other"), w, nil, 10, 1024)
	require.Error(t, err)
}

func TestParquetWideDecimal(t *testing.T) {
	api, w := parquetFixture(t)
	page, err := api.ReadMeasurementPage(core.WithTenant(t.Context(), "t"), w, nil, 1, 1024)
	require.NoError(t, err)
	require.Len(t, page, 1)
	require.Equal(t, wideReading, *page[0].Value)
}

func TestParquetBytePrefix(t *testing.T) {
	api, w := parquetFixture(t)
	ctx := core.WithTenant(t.Context(), "t")
	require.NoError(t, api.RDB.Database.Exec("UPDATE measurement_events SET text_value = ? WHERE payload_id = ?", strings.Repeat("x", 500), []byte{2}).Error)
	page, err := api.ReadMeasurementPage(ctx, w, nil, 10, 128)
	require.NoError(t, err)
	require.Len(t, page, 1)
	after := page[0].MeasurementKey
	next, err := api.ReadMeasurementPage(ctx, w, &after, 10, 128)
	var large *MeasurementTooLarge
	require.ErrorAs(t, err, &large)
	require.Empty(t, next)
	require.Equal(t, []byte{2}, large.PayloadID)
	require.Equal(t, []byte{1}, after.PayloadID)
}

func TestParquetSparseRunLimit(t *testing.T) {
	at := time.Unix(50, 0).UTC()
	markers := make([]ParquetMarker, 100_000)
	for i := range markers {
		ts := at.Add(time.Duration(i) * time.Second)
		markers[i] = ParquetMarker{BatchID: int64(i + 1), Earliest: ts, Latest: ts}
	}
	w, err := PlanWindows(markers, []ChunkRange{{at, at.Add(48 * time.Hour)}})
	require.NoError(t, err)
	require.Len(t, w, len(markers))
	for i, window := range w {
		if ids := window.batches(); len(ids) != 1 || ids[0] != int64(i+1) {
			t.Fatalf("window %d has batches %v", i, ids)
		}
	}
}

func TestParquetPayloadFailure(t *testing.T) {
	api, w := parquetFixture(t)
	ctx := core.WithTenant(t.Context(), "t")
	first, err := api.ReadMeasurementPage(ctx, w, nil, 1, 1024)
	require.NoError(t, err)
	require.Len(t, first, 1)
	after := first[0].MeasurementKey
	require.NoError(t, api.RDB.Database.Callback().Query().After("gorm:query").Register("test:late", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*[]ParquetMeasurement); ok {
			tx.AddError(context.DeadlineExceeded)
		}
	}))
	page, err := api.ReadMeasurementPage(ctx, w, &after, 1, 1024)
	require.ErrorIs(t, err, ErrMeasurementTimeout)
	require.Nil(t, page)
	require.Equal(t, []byte{1}, after.PayloadID)
}

func TestParquetSplitSeekTie(t *testing.T) {
	api, w := parquetFixture(t)
	ctx := core.WithTenant(t.Context(), "t")
	at := w.Start
	w.Start = at.Add(-3 * time.Second)
	require.NoError(t, api.RDB.Database.Exec("UPDATE measurement_events SET occurred_time = ? WHERE batch_id = 9001", at.Add(500*time.Millisecond)).Error)
	w.markers = append(w.markers, ParquetMarker{BatchID: 9001, Earliest: at.Add(500 * time.Millisecond), Latest: at.Add(500 * time.Millisecond)})
	first, err := api.ReadMeasurementPage(ctx, w, nil, 1, 1024)
	require.NoError(t, err)
	require.Len(t, first, 1)
	after := &first[0].MeasurementKey
	left, right, ok := w.Halve(after)
	require.True(t, ok)
	page, err := api.ReadMeasurementPage(ctx, left, after, 10, 1024)
	require.NoError(t, err)
	require.Len(t, page, 1)
	require.Equal(t, []byte{2}, page[0].PayloadID)
	page, err = api.ReadMeasurementPage(ctx, right, nil, 10, 1024)
	require.NoError(t, err)
	require.Len(t, page, 1)
	require.Equal(t, []byte{3}, page[0].PayloadID)
}
