// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package parquet

import (
	"crypto/sha256"
	"testing"

	"github.com/devicechain-io/dc-event-management/internal/parquetfile"
	"github.com/devicechain-io/dc-event-management/internal/parquetstore"
	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func receiptFixture(t *testing.T) (*export, []model.ParquetMeasurement) {
	w := fixture(t)
	ctx, cancel := turnContext(core.WithTenant(t.Context(), "t"))
	t.Cleanup(cancel)
	run := model.ParquetRun{TenantId: "t", RunID: "old", ExportID: "x", State: model.ParquetRunPublished}
	x := &export{Turn: w.pod.turn(ctx, "t"), store: w.store, prefix: "x/",
		ParquetClaims: model.ParquetClaims{DB: w.api.RDB.DB(ctx)}}
	require.NoError(t, x.DB.Create(&run).Error)
	x.pin = run
	x.pin.RunID = "next"
	rows := make([]model.ParquetMeasurement, 2000)
	for i := range rows {
		rows[i] = model.ParquetMeasurement{TenantID: "t", EventID: []byte{0, 255}, Value: new("999999999999.99999999"),
			MeasurementKey: model.MeasurementKey{OccurredTime: day, PayloadID: []byte{byte(i >> 8), byte(i)}}}
	}
	return x, rows
}

func saveReceipt(t *testing.T, x *export, ordinal int64, rows []model.ParquetMeasurement, key string) {
	t.Helper()
	p, err := parquetfile.EncodePart(func(yield func([]model.ParquetMeasurement, error) bool) { yield(rows, nil) })
	require.NoError(t, err)
	sum := sha256.Sum256(p.Data)
	require.NoError(t, x.DB.Create(&model.ParquetPart{TenantId: "t", RunID: "old", Kind: "DATA",
		State: "VERIFIED", Day: day, Ordinal: ordinal, First: p.First, Last: p.Last, ObjectKey: key,
		Length: int64(len(p.Data)), SHA256: sum[:], RowCount: int64(p.Count)}).Error)
	x.store.(*localStore).files[x.prefix+key] = p.Data
}

func TestReceiptChangedValue(t *testing.T) {
	x, rows := receiptFixture(t)
	saveReceipt(t, x, 1, rows, "part")
	require.NoError(t, x.DB.Callback().Query().Before("gorm:query").Register("test:page", func(tx *gorm.DB) {
		require.Equal(t, 0, x.requests)
	}))
	rows[0].BatchID = 99
	rows[1].Value = new("999999999999.99999998")
	rows[2].Unit = new("")
	rows[3].EventID = []byte{0, 254}
	var page receiptPage
	require.NoError(t, x.receipts(rows, &page))
	require.Equal(t, different, page.Matches[1])
	require.Equal(t, different, page.Matches[2])
	require.Equal(t, different, page.Matches[3])
	require.Equal(t, same, page.Matches[0])
	require.Equal(t, same, page.Matches[1999])
	require.Equal(t, 1, x.requests)
}

func TestReceiptConflictSurvivesLaterMatch(t *testing.T) {
	x, rows := receiptFixture(t)
	saveReceipt(t, x, 1, rows[:1], "before")
	rows[0].Value = nil
	saveReceipt(t, x, 2, rows[:1], "after")
	var page receiptPage
	require.NoError(t, x.receipts(rows[:1], &page))
	require.Equal(t, []receipt{different}, page.Matches)
	require.Equal(t, 2, x.requests)
}

func TestReceiptNoOverlap(t *testing.T) {
	x, rows := receiptFixture(t)
	early := rows[0]
	early.PayloadID = []byte{0}
	saveReceipt(t, x, 1, []model.ParquetMeasurement{early}, "early")
	queries := 0
	require.NoError(t, x.DB.Callback().Query().Before("gorm:query").Register("test:count", func(*gorm.DB) { queries++ }))
	var page receiptPage
	require.NoError(t, x.receipts(rows, &page))
	require.Equal(t, 1, queries)
	require.Zero(t, x.requests)
	require.Equal(t, make([]receipt, len(rows)), page.Matches)
}

func TestReceiptMissing(t *testing.T) {
	x, rows := receiptFixture(t)
	saveReceipt(t, x, 1, rows, "gone")
	delete(x.store.(*localStore).files, "x/gone")
	var page receiptPage
	require.ErrorIs(t, x.receipts(rows, &page), ErrHold)
	require.Equal(t, 1, x.requests)
}

func TestReceiptIntegrity(t *testing.T) {
	x, rows := receiptFixture(t)
	saveReceipt(t, x, 1, rows, "file")
	store := x.store.(*localStore)
	store.fail = parquetstore.ErrUnreachable
	var page receiptPage
	require.ErrorIs(t, x.receipts(rows, &page), parquetstore.ErrUnreachable)
	store.fail = nil
	data := store.files["x/file"]
	parts := x.DB.Model(&model.ParquetPart{}).Where("run_id = ?", "old")
	sum := sha256.Sum256(data)
	sum[0] ^= 1
	require.NoError(t, parts.Update("sha256", sum[:]).Error)
	require.ErrorIs(t, x.receipts(rows, &page), ErrHold)
	data[0] ^= 1
	sum = sha256.Sum256(data)
	require.NoError(t, parts.Update("sha256", sum[:]).Error)
	require.ErrorIs(t, x.receipts(rows, &page), ErrHold)
	sum = sha256.Sum256(data[1:])
	require.NoError(t, parts.Update("sha256", sum[:]).Error)
	store.files["x/file"] = data[1:]
	require.ErrorIs(t, x.receipts(rows, &page), ErrHold)
}

func TestReceiptResume(t *testing.T) {
	x, rows := receiptFixture(t)
	saveReceipt(t, x, 1, rows[:1], "one")
	saveReceipt(t, x, 2, rows[2:], "two")
	x.remaining = int64(len(x.store.(*localStore).files["x/one"]))
	var page receiptPage
	require.ErrorIs(t, x.receipts(rows, &page), ErrYield)
	require.Equal(t, model.PartCursor{Ordinal: 1, RunID: "old"}, page.After)
	require.Equal(t, 1, x.requests)
	delete(x.store.(*localStore).files, "x/one")
	x.Turn = NewPod(func() bool { return false }).turn(x.ctx, "t")
	require.NoError(t, x.receipts(rows, &page))
	require.Equal(t, same, page.Matches[0])
	require.Equal(t, unknown, page.Matches[1])
	require.Equal(t, same, page.Matches[2])
	require.Equal(t, 1, x.requests)
}
