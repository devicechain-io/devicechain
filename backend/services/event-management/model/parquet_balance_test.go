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

func balanceFixture(t *testing.T, ids ...int64) (*Api, ParquetClaims, ParquetRun) {
	t.Helper()
	api, w := parquetFixture(t)
	db := api.RDB.Database
	require.NoError(t, db.Migrator().CreateTable(&rdb.PurgedTenant{}))
	require.NoError(t, createParquetTables(db))
	require.NoError(t, NewParquetRunsSchema().Migrate(db))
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

func TestParquetBalancePerMarker(t *testing.T) {
	api, c, pin := balanceFixture(t, 1, 2)
	// Two expected and two found, but the surplus belongs to batch 2.
	err := api.BalanceParquet(c.DB.Statement.Context, pin, map[int64]ParquetBatchCounts{2: {NewRows: 2}})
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
	err := api.BalanceParquet(c.DB.Statement.Context, pin, nil)
	require.ErrorIs(t, err, ErrParquetBalanceRetry)
	require.ErrorIs(t, err, ErrMeasurementTimeout)
	require.Empty(t, balanceGaps(t, c))
	require.NoError(t, c.Renew(pin))
}

func TestParquetBalanceSurvivors(t *testing.T) {
	api, c, pin := balanceFixture(t, 1, 2)
	require.NoError(t, c.DB.Model(&ParquetMarker{}).Where("batch_id = ?", 1).Update("count", 4).Error)
	counts := map[int64]ParquetBatchCounts{1: {NewRows: 1, AlreadyPublished: 1}}
	ctx := c.DB.Statement.Context
	require.NoError(t, api.BalanceParquet(ctx, pin, counts))
	require.NoError(t, NewParquetGapsSchema().Migrate(c.DB))
	// Lost reply, then a source outage. Durable evidence suffices.
	require.NoError(t, c.DB.Exec("DROP TABLE measurement_events").Error)
	require.NoError(t, api.BalanceParquet(ctx, pin, counts))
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
	counts[1] = ParquetBatchCounts{NewRows: 2}
	require.ErrorIs(t, api.BalanceParquet(ctx, pin, counts), ErrParquetBalanceConflict)
	require.Equal(t, gaps, balanceGaps(t, c))
}

func TestParquetBalanceFormerEpoch(t *testing.T) {
	_, c, pin := balanceFixture(t, 2)
	// The same pod reclaimed the run after the primary read, before save.
	require.NoError(t, c.DB.Model(&pin).Update("lease_until", pin.Cycle).Error)
	next, err := c.Claim(pin.LeaseOwner)
	require.NoError(t, err)
	require.Equal(t, pin.Epoch+1, next.Epoch)
	gaps := []ParquetGap{{TenantId: pin.TenantId, RunID: pin.RunID, BatchID: 2,
		Expected: 1, Missing: 1, Reason: "SOURCE_MISSING"}}
	require.ErrorIs(t, c.saveParquetGaps(pin, gaps), ErrParquetLeaseLost)
	require.Empty(t, balanceGaps(t, c))
}

func TestParquetBalanceSecondRead(t *testing.T) {
	api, c, pin := balanceFixture(t, 1)
	require.ErrorIs(t, api.BalanceParquet(c.DB.Statement.Context, pin, nil), ErrParquetBalanceConflict)
	require.Empty(t, balanceGaps(t, c))
}

func TestParquetBalanceFull(t *testing.T) {
	api, c, pin := balanceFixture(t, 1, 2)
	require.NoError(t, c.DB.Exec("DROP TABLE measurement_events").Error)
	require.NoError(t, api.BalanceParquet(c.DB.Statement.Context, pin, map[int64]ParquetBatchCounts{
		1: {NewRows: 1}, 2: {AlreadyPublished: 1},
	}))
	require.Empty(t, balanceGaps(t, c))
}

func TestParquetGapSchema(t *testing.T) {
	require.Equal(t, "20270622000405", Migrations[migrationPosition(t, NewParquetGapsSchema().ID)].ID)
	api, c, pin := balanceFixture(t, 2)
	require.ErrorIs(t, api.BalanceParquet(core.WithTenant(t.Context(), "other"), pin, nil), ErrParquetLeaseLost)
	require.Empty(t, balanceGaps(t, c))
	require.NoError(t, api.BalanceParquet(c.DB.Statement.Context, pin, nil))
	require.Len(t, balanceGaps(t, c), 1)
	require.Error(t, c.DB.Model(&ParquetGap{}).Where("batch_id = ?", 2).Update("reason", "UNKNOWN").Error)
}

func TestParquetBalanceAcrossPages(t *testing.T) {
	api, c, pin := balanceFixture(t, 1)
	counts := map[int64]ParquetBatchCounts{1: {NewRows: 1}}
	var markers []ParquetMarker
	var links []ParquetRunMarker
	for i := 2; i <= rdb.KeyBatchSize+1; i++ {
		id := int64(i)
		markers = append(markers, ParquetMarker{TenantId: "t", ExportID: pin.ExportID, BatchID: id, Count: 1,
			Earliest: time.Unix(50, 0).UTC(), Latest: time.Unix(50, 0).UTC()})
		links = append(links, ParquetRunMarker{TenantId: "t", ExportID: pin.ExportID, BatchID: id, RunID: pin.RunID})
		counts[id] = ParquetBatchCounts{AlreadyPublished: 1}
	}
	require.NoError(t, rdb.CreateChunked(c.DB, &markers).Error)
	require.NoError(t, rdb.CreateChunked(c.DB, &links).Error)
	counts[rdb.KeyBatchSize+1] = ParquetBatchCounts{NewRows: 1}
	require.NoError(t, c.DB.Model(&ParquetMarker{}).Where("batch_id = ?", rdb.KeyBatchSize+1).
		Update("count", 2).Error)
	require.NoError(t, api.BalanceParquet(c.DB.Statement.Context, pin, counts))
	gaps := balanceGaps(t, c)
	require.Len(t, gaps, 1)
	require.EqualValues(t, rdb.KeyBatchSize+1, gaps[0].BatchID)
}

func TestParquetBalanceCorruptReading(t *testing.T) {
	api, c, pin := balanceFixture(t, 1)
	require.NoError(t, c.DB.Model(&ParquetMarker{}).Where("batch_id = ?", 1).Update("count", 2).Error)
	require.NoError(t, c.DB.Exec("UPDATE measurement_events SET payload_id = ? WHERE batch_id = 1", []byte{}).Error)
	err := api.BalanceParquet(c.DB.Statement.Context, pin, map[int64]ParquetBatchCounts{1: {NewRows: 1}})
	require.ErrorIs(t, err, ErrParquetBalanceConflict)
	require.Empty(t, balanceGaps(t, c))
}
