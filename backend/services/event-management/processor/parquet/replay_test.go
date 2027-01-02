// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package parquet

import (
	"context"
	"crypto/sha256"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/internal/parquetfile"
	"github.com/devicechain-io/dc-event-management/internal/parquetmanifest"
	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Publish one reading, drop it, then send it under a new batch number.
func replayFixture(t *testing.T, extra int) (*Worker, *gorm.DB) {
	t.Helper()
	w := fixture(t)
	db := w.api.RDB.DB(core.WithTenant(t.Context(), "t"))
	require.NoError(t, db.Exec("DELETE FROM measurement_events WHERE occurred_time > ?", day).Error)
	require.NoError(t, db.Exec("UPDATE parquet_markers SET count = 1, latest = ?", day).Error)
	published(t, w, 1, 1, 0)
	require.NoError(t, db.Exec("DELETE FROM measurement_events").Error)
	require.NoError(t, db.Exec("UPDATE parquet_jobs SET next_cycle = ?", day.Add(time.Hour)).Error)
	require.NoError(t, db.Create(&model.ParquetMarker{TenantId: "t", ExportID: strings.Repeat("a", 32),
		BatchID: 2, Earliest: day, Latest: day, Count: int64(extra + 1)}).Error)
	for i := range extra + 1 {
		id := append(make([]byte, 31), byte(i+1))
		require.NoError(t, db.Exec(`INSERT INTO measurement_events
			(tenant_id, occurred_time, payload_id, event_id, event_type, device_token, name, batch_id)
			VALUES ('t', ?, ?, ?, 1, 'd', 'x', 2)`, day, id, id).Error)
	}
	return w, db
}

func replayRoot(t *testing.T, w *Worker, db *gorm.DB, fresh int) {
	t.Helper()
	require.NoError(t, w.RunOnce(t.Context()))
	var p model.ParquetProgress
	require.NoError(t, db.Where("cycle = ?", day.Add(time.Hour)).Take(&p).Error)
	require.True(t, p.ScanComplete)
	root, err := parquetmanifest.Decode(w.store.(*localStore).files[strings.Repeat("a", 32)+"/"+p.RootKey], nil)
	require.NoError(t, err)
	require.EqualValues(t, 1, root.Already)
	require.EqualValues(t, fresh, root.New)
	require.Zero(t, root.Missing)
	require.Len(t, root.Files, min(1, fresh))
}

func TestReplayBalance(t *testing.T) {
	w, db := replayFixture(t, 2)
	replayRoot(t, w, db, 2)
}

func TestReplayOnly(t *testing.T) {
	w, db := replayFixture(t, 0)
	replayRoot(t, w, db, 0)
}

// A newly calculated value cannot stop the export: the first one stands.
func TestReplayChanged(t *testing.T) {
	w, db := replayFixture(t, 1)
	require.NoError(t, db.Exec("UPDATE measurement_events SET value = '2.82362500'").Error)
	replayRoot(t, w, db, 1)
}

func TestReplayMissingPart(t *testing.T) {
	w, _ := replayFixture(t, 1)
	clear(w.store.(*localStore).files)
	require.ErrorIs(t, w.RunOnce(t.Context()), ErrHold)
	require.Empty(t, w.store.(*localStore).files)
}

func TestReplayOtherTenant(t *testing.T) {
	w, db := replayFixture(t, 1)
	var old model.ParquetRun
	require.NoError(t, db.Take(&old).Error)
	require.NoError(t, db.Exec("UPDATE parquet_runs SET tenant_id = 'other' WHERE run_id = ?", old.RunID).Error)
	require.NoError(t, w.RunOnce(t.Context()))
	var p model.ParquetProgress
	require.NoError(t, db.Take(&p).Error)
	require.EqualValues(t, 2, p.NewRows)
}

func TestReplayResume(t *testing.T) {
	w, db := replayFixture(t, 2)
	var first model.ParquetPart
	require.NoError(t, db.Take(&first).Error)
	second := first
	second.Ordinal++
	second.ObjectKey = "another"
	require.NoError(t, db.Create(&second).Error)
	store := w.store.(*localStore)
	prefix := strings.Repeat("a", 32) + "/"
	store.files[prefix+second.ObjectKey] = store.files[prefix+first.ObjectKey]
	sys := w.api.RDB.DB(core.WithSystemContext(t.Context()))
	limited := func(turn *Turn, pin model.ParquetRun) error {
		x := export{Turn: turn, api: w.api, pin: pin, store: store}
		x.DB = w.api.RDB.DB(turn.ctx)
		turn.remaining = first.Length
		err := x.resume(w)
		require.Equal(t, 1, turn.requests)
		require.NoError(t, x.Release(pin))
		return err
	}
	require.ErrorIs(t, w.pod.Next(sys, "first", limited), ErrYield)
	var result model.ParquetResult
	require.NoError(t, db.Take(&result).Error)
	require.Zero(t, result.Found)
	delete(store.files, prefix+first.ObjectKey)
	// Crash after freeze, before PUT. Regeneration needs only the source.
	require.ErrorIs(t, w.pod.Next(sys, "next", limited), ErrYield)
	var frozen model.ParquetPart
	require.NoError(t, db.Where("state = 'FROZEN'").Take(&frozen).Error)
	require.EqualValues(t, 2, frozen.RowCount)
	delete(store.files, prefix+second.ObjectKey)
	replayRoot(t, w, db, 2)
}

// Regeneration reads in pages as small as the rows it still needs. Skipped
// rows at the end of such a page must stay skipped on the next one.
func TestReplayRegeneratesAcrossSkippedRows(t *testing.T) {
	w, db := replayFixture(t, 5)
	// Six rows were sent again. The third and fourth of them were exported.
	var part model.ParquetPart
	require.NoError(t, db.Take(&part).Error)
	store := w.store.(*localStore)
	prefix := strings.Repeat("a", 32) + "/"
	id := func(i byte) []byte { return append(make([]byte, 31), i) }
	rows := []model.ParquetMeasurement{
		{TenantID: "t", MeasurementKey: model.MeasurementKey{OccurredTime: day, PayloadID: id(3)}, EventID: id(3), EventType: 1, DeviceToken: "d", Name: "x"},
		{TenantID: "t", MeasurementKey: model.MeasurementKey{OccurredTime: day, PayloadID: id(4)}, EventID: id(4), EventType: 1, DeviceToken: "d", Name: "x"},
	}
	encoded, err := parquetfile.EncodePart(func(yield func([]model.ParquetMeasurement, error) bool) { yield(rows, nil) })
	require.NoError(t, err)
	sum := sha256.Sum256(encoded.Data)
	require.NoError(t, db.Model(&model.ParquetPart{}).Where("run_id = ?", part.RunID).Updates(map[string]any{
		"sha256": sum[:], "length": len(encoded.Data), "row_count": 2,
		"first_payload_id": id(3), "last_payload_id": id(4)}).Error)
	store.files[prefix+part.ObjectKey] = encoded.Data

	// Stop after the freeze, so that the file is built a second time.
	sys := w.api.RDB.DB(core.WithSystemContext(t.Context()))
	require.ErrorIs(t, w.pod.Next(sys, "first", func(turn *Turn, pin model.ParquetRun) error {
		x := export{Turn: turn, api: w.api, pin: pin, store: store}
		x.DB = w.api.RDB.DB(turn.ctx)
		turn.remaining = int64(len(encoded.Data))
		err := x.resume(w)
		require.NoError(t, x.Release(pin))
		return err
	}), ErrYield)
	var frozen model.ParquetPart
	require.NoError(t, db.Where("state = 'FROZEN'").Take(&frozen).Error)
	require.EqualValues(t, 4, frozen.RowCount)
	reads, before := 0, 0
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:reads", func(tx *gorm.DB) {
		if tx.Statement.Table == "measurement_events" {
			reads++
		} else if tx.Statement.Table == "parquet_parts" && reads > 0 && before == 0 {
			before = reads
		}
	}))
	require.NoError(t, w.RunOnce(t.Context()))
	require.Equal(t, 2, before) // sizes and values of one page: skipped rows cost no page each
	var p model.ParquetProgress
	require.NoError(t, db.Where("cycle = ?", day.Add(time.Hour)).Take(&p).Error)
	require.EqualValues(t, 4, p.NewRows)
	require.EqualValues(t, 2, p.AlreadyPublished)
}

// Retention removed a row while the history was still being read.
func TestReplayPageChanged(t *testing.T) {
	x, rows := receiptFixture(t)
	saveReceipt(t, x, 1, rows[:1], "file")
	replay := model.ParquetReplay{Source: [32]byte{1}, After: model.PartCursor{Ordinal: 9, RunID: "z"}, Matches: []byte{0, 0, 0}}
	left, err := x.filterPage(rows[:2], model.ChunkRange{}, nil, &replay, false)
	require.NoError(t, err)
	require.Len(t, left, 1)
	require.Len(t, replay.Skipped, 1)
}

// The page whose history walk was saved is now too slow to read whole.
func TestReplaySavedPageTimesOut(t *testing.T) {
	w, db := replayFixture(t, 0)
	require.NoError(t, db.Exec("UPDATE parquet_markers SET latest = ?, count = 2", day.Add(time.Hour)).Error)
	id := append(make([]byte, 31), 7)
	require.NoError(t, db.Exec(`INSERT INTO measurement_events
		(tenant_id, occurred_time, payload_id, event_id, event_type, device_token, name, batch_id)
		VALUES ('t', ?, ?, ?, 1, 'd', 'x', 2)`, day.Add(time.Hour), id, id).Error)
	sys := w.api.RDB.DB(core.WithSystemContext(t.Context()))
	require.NoError(t, w.pod.Next(sys, "first", func(turn *Turn, pin model.ParquetRun) error {
		x := export{Turn: turn, api: w.api, pin: pin}
		x.DB = w.api.RDB.DB(turn.ctx)
		require.NoError(t, x.SaveReplay(pin, nil, model.ParquetReplay{
			Window: model.ChunkRange{Start: day, End: day.Add(time.Hour + time.Microsecond)}, Source: [32]byte{1},
			After: model.PartCursor{Ordinal: 1, RunID: "z"}, Matches: []byte{0, 0}}))
		return x.Release(pin)
	}))
	slow := true
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:timeout", func(tx *gorm.DB) {
		if slow && tx.Statement.Table == "measurement_events" {
			slow = false
			tx.AddError(context.DeadlineExceeded)
		}
	}))
	replayRoot(t, w, db, 1)
	require.False(t, slow)
}
