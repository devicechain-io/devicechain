// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func unscannedFixture(t *testing.T, ids ...int64) (*Api, ParquetClaims, ParquetRun) {
	t.Helper()
	api, w := parquetFixture(t)
	db := api.RDB.Database
	require.NoError(t, db.Migrator().CreateTable(&rdb.PurgedTenant{}))
	require.NoError(t, createParquetTables(db))
	require.NoError(t, NewParquetRunsSchema().Migrate(db))
	require.NoError(t, NewParquetLifecycleSchema().Migrate(db))
	require.NoError(t, NewParquetPartsSchema().Migrate(db))
	require.NoError(t, NewParquetGapsSchema().Migrate(db))
	require.NoError(t, rdb.RegisterTenantScoping(db))
	require.NoError(t, rdb.RegisterTenantFence(db))
	db = db.WithContext(core.WithSystemContext(t.Context()))
	c := seedClaim(t, db, "t", ids...)
	c.page, c.capacity = 0, 0
	require.NoError(t, c.DB.Model(&ParquetMarker{}).Where("export_id = ?", "x").
		Updates(map[string]any{"earliest": w.Start, "latest": w.Start}).Error)
	return api, c, firstClaim(t, c)
}

func balanceFixture(t *testing.T, ids ...int64) (*Api, ParquetClaims, ParquetRun) {
	t.Helper()
	api, c, pin := unscannedFixture(t, ids...)
	at := time.Unix(50, 0).UTC()
	require.NoError(t, c.CheckpointEmpty(pin, ChunkRange{at, at.Add(time.Second)}, nil, true))
	return api, c, pin
}

func TestParquetBalancePinnedExport(t *testing.T) {
	_, c, pin := balanceFixture(t, 1)
	require.NoError(t, c.DB.Create(&ParquetRunMarker{TenantId: pin.TenantId, ExportID: "old", BatchID: 2, RunID: pin.RunID}).Error)
	var page parquetBalancePage
	require.NoError(t, c.loadBalancePage(pin, nil, &page))
	require.Len(t, page.results, 1)
}

func TestParquetBalanceUnreadMarker(t *testing.T) {
	api, c, pin := balanceFixture(t, 1)
	// Batch 1 still exists on the primary, but no verified prefix found it.
	err := api.BalanceParquet(c.DB.Statement.Context, pin)
	require.ErrorIs(t, err, ErrParquetBalanceConflict)
	require.Empty(t, balanceGaps(t, c))
}

func balanceCounts(t *testing.T, c ParquetClaims, id, fresh, prior int64) {
	t.Helper()
	require.NoError(t, c.DB.Model(&ParquetResult{}).Where("batch_id = ?", id).
		Updates(map[string]any{"found": fresh + prior, "new_rows": fresh, "already_published": prior}).Error)
}

func TestParquetBalanceIncompleteScan(t *testing.T) {
	api, c, pin := unscannedFixture(t, 2)
	require.ErrorIs(t, api.BalanceParquet(c.DB.Statement.Context, pin), ErrParquetPart)
	require.Empty(t, balanceGaps(t, c))
}

func TestParquetBalanceFrozenPart(t *testing.T) {
	api, c, pin := unscannedFixture(t, 2)
	at := time.Unix(50, 0).UTC()
	key := MeasurementKey{at, []byte{1}}
	_, err := c.FreezePart(pin, PartInput{
		Window: ChunkRange{at, at.Add(time.Second)}, First: key, Last: key,
		EncoderVersion: "v1", Length: 1, Digest: [32]byte{1}, Counts: map[int64]int64{2: 1},
	})
	require.NoError(t, err)
	// Exercise the intent guard independently of the scan flag.
	require.NoError(t, c.DB.Model(&ParquetProgress{}).Where("run_id = ?", pin.RunID).Update("scan_complete", true).Error)
	require.ErrorIs(t, api.BalanceParquet(c.DB.Statement.Context, pin), ErrParquetPart)
	require.Empty(t, balanceGaps(t, c))
}

func TestParquetBalanceResume(t *testing.T) {
	api, c, pin := balanceFixture(t, 2, 3)
	at := time.Unix(51, 0).UTC()
	require.NoError(t, c.DB.Model(&ParquetMarker{}).Where("batch_id = ?", 3).
		Updates(map[string]any{"earliest": at, "latest": at}).Error)

	reads := 0
	require.NoError(t, c.DB.Callback().Query().After("gorm:query").Register("test:interrupt", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*[]measurementSize); ok {
			reads++
			if reads == 2 {
				tx.AddError(context.DeadlineExceeded)
			}
		}
	}))
	ctx := c.DB.Statement.Context
	require.ErrorIs(t, api.BalanceParquet(ctx, pin), ErrMeasurementTimeout)
	gaps := balanceGaps(t, c)
	require.Len(t, gaps, 1)
	require.EqualValues(t, 2, gaps[0].BatchID)
	require.NoError(t, c.DB.Model(&pin).Update("lease_until", pin.Cycle).Error)
	next := firstClaim(t, c)
	require.NoError(t, api.BalanceParquet(ctx, next))
	require.Equal(t, 3, reads)
	require.Len(t, balanceGaps(t, c), 2)
}

func TestParquetBalanceSplitTimeout(t *testing.T) {
	api, c, pin := balanceFixture(t, 1)
	at := time.Unix(50, 0).UTC()
	require.NoError(t, c.DB.Model(&ParquetMarker{}).Where("batch_id = ?", 1).
		Updates(map[string]any{"earliest": at.Add(-3 * time.Second), "latest": at.Add(time.Second), "count": 2}).Error)
	balanceCounts(t, c, 1, 1, 0)
	reads := 0
	require.NoError(t, c.DB.Callback().Query().After("gorm:query").Register("test:split", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*[]measurementSize); ok {
			reads++
			if reads == 2 {
				tx.AddError(context.DeadlineExceeded)
			}
		}
	}))
	require.NoError(t, api.BalanceParquet(c.DB.Statement.Context, pin))
	require.Equal(t, 4, reads) // prefix, timeout, left with strict seek, right
	require.Len(t, balanceGaps(t, c), 1)
}

func TestParquetBalanceInconsistentResult(t *testing.T) {
	api, c, pin := balanceFixture(t, 1)
	require.NoError(t, c.DB.Model(&ParquetResult{}).Where("batch_id = ?", 1).Update("new_rows", 1).Error)
	require.ErrorIs(t, api.BalanceParquet(c.DB.Statement.Context, pin), ErrParquetBalanceConflict)
	require.Empty(t, balanceGaps(t, c))
}

func TestParquetBalancePerMarker(t *testing.T) {
	api, c, pin := balanceFixture(t, 1, 2)
	// Two expected and two found, but the surplus belongs to batch 2.
	balanceCounts(t, c, 2, 2, 0)
	err := api.BalanceParquet(c.DB.Statement.Context, pin)
	require.ErrorIs(t, err, ErrParquetBalanceConflict)
	var got ParquetRun
	require.NoError(t, c.DB.First(&got).Error)
	require.Equal(t, ParquetRunHold, got.State)
	require.Equal(t, "CONFLICT", got.ErrorClass)
	require.Empty(t, balanceGaps(t, c))
}

func balanceGaps(t *testing.T, c ParquetClaims) []ParquetGap {
	t.Helper()
	var gaps []ParquetGap
	require.NoError(t, c.DB.Order("batch_id").Find(&gaps).Error)
	return gaps
}

func TestParquetBalanceTimeout(t *testing.T) {
	api, c, pin := balanceFixture(t, 1)
	require.NoError(t, c.DB.Callback().Query().After("gorm:query").Register("test:timeout", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*[]ParquetMeasurement); ok {
			tx.AddError(context.DeadlineExceeded)
		}
	}))
	err := api.BalanceParquet(c.DB.Statement.Context, pin)
	require.ErrorIs(t, err, ErrParquetBalanceRetry)
	require.ErrorIs(t, err, ErrMeasurementTimeout)
	require.Empty(t, balanceGaps(t, c))
	require.NoError(t, c.Renew(pin))
}

func TestParquetBalanceSurvivors(t *testing.T) {
	api, c, pin := balanceFixture(t, 1, 2)
	require.NoError(t, c.DB.Model(&ParquetMarker{}).Where("batch_id = ?", 1).Update("count", 4).Error)
	balanceCounts(t, c, 1, 1, 1)
	ctx := c.DB.Statement.Context
	require.NoError(t, api.BalanceParquet(ctx, pin))
	require.NoError(t, NewParquetGapsSchema().Migrate(c.DB))
	// Lost reply, then a source outage. Durable evidence suffices.
	require.NoError(t, c.DB.Exec("DROP TABLE measurement_events").Error)
	require.NoError(t, api.BalanceParquet(ctx, pin))
	gaps := balanceGaps(t, c)
	require.Len(t, gaps, 2)
	g := gaps[0]
	require.Equal(t, pin.RunID, g.RunID)
	require.Equal(t, "t", g.TenantId)
	require.EqualValues(t, 1, g.BatchID)
	require.EqualValues(t, 4, g.Expected)
	require.EqualValues(t, 1, g.NewRows)
	require.EqualValues(t, 1, g.AlreadyPublished)
	require.EqualValues(t, 2, g.Missing)
	require.True(t, time.Unix(50, 0).Equal(g.Earliest) && g.Earliest.Equal(g.Latest))
	require.Equal(t, "SOURCE_MISSING", g.Reason)
	require.EqualValues(t, 1, gaps[1].Missing)
	require.EqualValues(t, 2, gaps[1].BatchID)
	balanceCounts(t, c, 1, 2, 0)
	require.ErrorIs(t, api.BalanceParquet(ctx, pin), ErrParquetBalanceConflict)
	require.Equal(t, gaps, balanceGaps(t, c))
}

func TestParquetBalanceFormerEpoch(t *testing.T) {
	_, c, pin := balanceFixture(t, 2)
	// The same pod reclaimed the run after the primary read, before save.
	require.NoError(t, c.DB.Model(&pin).Update("lease_until", pin.Cycle).Error)
	next, err := c.Claim(pin.LeaseOwner)
	require.NoError(t, err)
	require.Equal(t, pin.Epoch+1, next.Epoch)
	gap := ParquetGap{TenantId: pin.TenantId, RunID: pin.RunID, BatchID: 2,
		Expected: 1, Missing: 1, Reason: "SOURCE_MISSING"}
	require.ErrorIs(t, c.saveParquetGap(pin, gap), ErrParquetLeaseLost)
	require.Empty(t, balanceGaps(t, c))
}

func TestParquetBalanceSecondRead(t *testing.T) {
	api, c, pin := balanceFixture(t, 1)
	require.ErrorIs(t, api.BalanceParquet(c.DB.Statement.Context, pin), ErrParquetBalanceConflict)
	require.Empty(t, balanceGaps(t, c))
}

func TestParquetBalanceFull(t *testing.T) {
	api, c, pin := balanceFixture(t, 1, 2)
	require.NoError(t, c.DB.Exec("DROP TABLE measurement_events").Error)
	balanceCounts(t, c, 1, 1, 0)
	balanceCounts(t, c, 2, 0, 1)
	require.NoError(t, api.BalanceParquet(c.DB.Statement.Context, pin))
	require.Empty(t, balanceGaps(t, c))
}

func TestParquetGapSchema(t *testing.T) {
	require.Equal(t, "20270622000405", Migrations[migrationPosition(t, NewParquetGapsSchema().ID)].ID)
	api, c, pin := balanceFixture(t, 2)
	require.ErrorIs(t, api.BalanceParquet(core.WithTenant(t.Context(), "other"), pin), ErrParquetLeaseLost)
	require.Empty(t, balanceGaps(t, c))
	require.NoError(t, api.BalanceParquet(c.DB.Statement.Context, pin))
	require.Len(t, balanceGaps(t, c), 1)
	require.Error(t, c.DB.Model(&ParquetGap{}).Where("batch_id = ?", 2).Update("reason", "UNKNOWN").Error)
}

func TestParquetBalanceAcrossPages(t *testing.T) {
	api, c, pin := balanceFixture(t, 1)
	balanceCounts(t, c, 1, 1, 0)
	var markers []ParquetMarker
	var links []ParquetResult
	for i := 2; i <= rdb.KeyBatchSize+1; i++ {
		id := int64(i)
		markers = append(markers, ParquetMarker{TenantId: "t", ExportID: pin.ExportID, BatchID: id, Count: 1,
			Earliest: time.Unix(50, 0).UTC(), Latest: time.Unix(50, 0).UTC()})
		links = append(links, ParquetResult{Found: 1, AlreadyPublished: 1,
			ParquetRunMarker: ParquetRunMarker{TenantId: "t", ExportID: pin.ExportID, BatchID: id, RunID: pin.RunID}})
	}
	require.NoError(t, rdb.CreateChunked(c.DB, &markers).Error)
	require.NoError(t, rdb.CreateChunked(c.DB, &links).Error)
	balanceCounts(t, c, rdb.KeyBatchSize+1, 1, 0)
	require.NoError(t, c.DB.Model(&ParquetMarker{}).Where("batch_id = ?", rdb.KeyBatchSize+1).
		Update("count", 2).Error)
	require.NoError(t, api.BalanceParquet(c.DB.Statement.Context, pin))
	gaps := balanceGaps(t, c)
	require.Len(t, gaps, 1)
	require.EqualValues(t, rdb.KeyBatchSize+1, gaps[0].BatchID)
}

func TestParquetBalanceCorruptReading(t *testing.T) {
	api, c, pin := balanceFixture(t, 1)
	require.NoError(t, c.DB.Model(&ParquetMarker{}).Where("batch_id = ?", 1).Update("count", 2).Error)
	require.NoError(t, c.DB.Exec("UPDATE measurement_events SET payload_id = ? WHERE batch_id = 1", []byte{}).Error)
	balanceCounts(t, c, 1, 1, 0)
	err := api.BalanceParquet(c.DB.Statement.Context, pin)
	require.ErrorIs(t, err, ErrParquetBalanceConflict)
	require.Empty(t, balanceGaps(t, c))
}
