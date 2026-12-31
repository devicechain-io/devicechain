// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

var (
	ErrParquetBalanceConflict = errors.New("Parquet marker evidence conflicts")
	ErrParquetBalanceRetry    = errors.New("Parquet balance unavailable")
)

const parquetSourceMissing = "SOURCE_MISSING"

// ParquetBatchCounts splits the committed source prefix before replay filtering.
type ParquetBatchCounts struct {
	NewRows          int64
	AlreadyPublished int64
}

// ParquetGap preserves the original inclusive marker interval and both
// verified survivor counts through source loss and lease takeover.
type ParquetGap struct {
	TenantId         string `gorm:"primaryKey;size:128"`
	RunID            string `gorm:"primaryKey"`
	BatchID          int64  `gorm:"primaryKey;autoIncrement:false"`
	Earliest         time.Time
	Latest           time.Time
	Expected         int64
	NewRows          int64
	AlreadyPublished int64
	Missing          int64
	Reason           string
}

func (ParquetGap) AuditExempt() bool { return true }

// BalanceParquet requires frozen membership, a completed scan and no unresolved
// part. Counts include each verified prefix exactly once. Omitted batches found
// zero rows. The caller supplies the renewal loop and schedules transient retries.
func (api *Api) BalanceParquet(ctx context.Context, pin ParquetRun, counts map[int64]ParquetBatchCounts) error {
	claims := ParquetClaims{DB: api.RDB.DB(ctx)}
	err := api.balanceMarkers(ctx, claims, pin, counts)
	if errors.Is(err, ErrParquetBalanceConflict) {
		err = claims.Transition(pin, ParquetRunHold, nil, "CONFLICT")
		if err == nil {
			return ErrParquetBalanceConflict
		}
	}
	switch {
	case err == nil, errors.Is(err, ErrParquetLeaseLost), errors.Is(err, core.ErrNoTenant):
		return err
	case errors.Is(err, ErrMeasurementTimeout):
		return errors.Join(ErrParquetBalanceRetry, ErrMeasurementTimeout)
	default:
		return ErrParquetBalanceRetry
	}
}

type parquetBalancePage struct {
	ids     []int64
	markers []ParquetMarker
	saved   []ParquetGap
}

// Membership is fixed, so a batch key suffices for an internal seek. Release
// the job and connection before opening any measurement snapshots.
func (c ParquetClaims) loadBalancePage(pin ParquetRun, after *int64, page *parquetBalancePage) error {
	return c.locked(&pin, func(tx *gorm.DB, _ ParquetJob, _ *ParquetRun, _ time.Time) error {
		q := tx.Model(&ParquetRunMarker{}).
			Where("tenant_id = ? AND run_id = ? AND export_id = ?", pin.TenantId, pin.RunID, pin.ExportID)
		if after != nil {
			q = q.Where("batch_id > ?", *after)
		}
		if err := q.Order("batch_id").Limit(rdb.KeyBatchSize).Pluck("batch_id", &page.ids).Error; err != nil || len(page.ids) == 0 {
			return err
		}
		markers := tx.Where("tenant_id = ? AND export_id = ?", pin.TenantId, pin.ExportID)
		if err := rdb.FindByKeys(markers, &page.markers, "batch_id", page.ids); err != nil {
			return err
		}
		gaps := tx.Where("tenant_id = ? AND run_id = ?", pin.TenantId, pin.RunID)
		return rdb.FindByKeys(gaps, &page.saved, "batch_id", page.ids)
	})
}

func (api *Api) balanceMarkers(ctx context.Context, c ParquetClaims, pin ParquetRun, counts map[int64]ParquetBatchCounts) error {
	seen := 0
	var after *int64
	for {
		var page parquetBalancePage
		if err := c.loadBalancePage(pin, after, &page); err != nil {
			return err
		}
		ids, markers, saved := page.ids, page.markers, page.saved
		if len(markers) != len(ids) || after == nil && len(ids) == 0 {
			return ErrParquetBalanceConflict
		}
		existing := make(map[int64]ParquetGap, len(saved))
		for _, g := range saved {
			existing[g.BatchID] = g
		}
		var deficits []ParquetMarker
		var gaps []ParquetGap
		for _, m := range markers {
			n, ok := counts[m.BatchID]
			if ok {
				seen++
			}
			// Subtract separately so even a corrupt bigint cannot wrap a sum.
			if m.Count <= 0 || m.Latest.Before(m.Earliest) || n.NewRows < 0 || n.AlreadyPublished < 0 ||
				n.NewRows > m.Count || n.AlreadyPublished > m.Count-n.NewRows {
				return ErrParquetBalanceConflict
			}
			missing := m.Count - n.NewRows - n.AlreadyPublished
			if g, ok := existing[m.BatchID]; ok {
				if g.Expected != m.Count || !g.Earliest.Equal(m.Earliest) || !g.Latest.Equal(m.Latest) ||
					g.NewRows != n.NewRows || g.AlreadyPublished != n.AlreadyPublished ||
					g.Missing != missing || missing == 0 || g.Reason != parquetSourceMissing {
					return ErrParquetBalanceConflict
				}
				continue
			}
			if missing > 0 {
				deficits = append(deficits, m)
				gaps = append(gaps, ParquetGap{
					TenantId: pin.TenantId, RunID: pin.RunID, BatchID: m.BatchID,
					Earliest: m.Earliest, Latest: m.Latest, Expected: m.Count,
					NewRows: n.NewRows, AlreadyPublished: n.AlreadyPublished,
					Missing: missing, Reason: parquetSourceMissing,
				})
			}
		}
		if len(ids) < rdb.KeyBatchSize && seen != len(counts) {
			return ErrParquetBalanceConflict
		}
		if len(gaps) > 0 {
			if err := api.confirmParquetGaps(ctx, deficits, counts); err != nil {
				return err
			}
			if err := c.saveParquetGaps(pin, gaps); err != nil {
				return err
			}
		}
		if len(ids) < rdb.KeyBatchSize {
			return nil
		}
		after = &ids[len(ids)-1]
	}
}

// The primary can lose more rows to retention after the part checkpoint.
// A surviving row beyond that checkpoint's counts needs investigation.
// PlanWindows coalesces overlapping markers, so enforce each row's own bounds.
func (api *Api) confirmParquetGaps(ctx context.Context, deficits []ParquetMarker, counts map[int64]ParquetBatchCounts) error {
	// A missing or invisible chunk catalog must never stand in for a
	// successful primary read. Cover the full marker intervals, even when
	// all their chunks have gone. PlanWindows splits at UTC day boundaries.
	span := ChunkRange{deficits[0].Earliest, deficits[0].Latest}
	byID := make(map[int64]ParquetMarker, len(deficits))
	remaining := make(map[int64]int64, len(deficits))
	for _, m := range deficits {
		if m.Earliest.Before(span.Start) {
			span.Start = m.Earliest
		}
		if m.Latest.After(span.End) {
			span.End = m.Latest
		}
		byID[m.BatchID] = m
		n := counts[m.BatchID]
		remaining[m.BatchID] = n.NewRows + n.AlreadyPublished
	}
	span.End = span.End.Add(time.Microsecond)
	windows, err := PlanWindows(deficits, []ChunkRange{span})
	if err != nil {
		return ErrParquetBalanceConflict
	}
	for _, w := range windows {
		var after *MeasurementKey
		for {
			page, err := api.ReadMeasurementPage(ctx, w, after, rdb.KeyBatchSize, 8<<20)
			if err != nil {
				var large *MeasurementTooLarge
				// The reader reports a changed prefix with an untyped error.
				if errors.As(err, &large) || err.Error() == "measurement prefix changed in snapshot" {
					return ErrParquetBalanceConflict
				}
				return err
			}
			if len(page) == 0 {
				break
			}
			for _, row := range page {
				m, ok := byID[row.BatchID]
				if !ok || row.TenantID != m.TenantId || row.OccurredTime.Before(m.Earliest) ||
					row.OccurredTime.After(m.Latest) || len(row.PayloadID) == 0 ||
					len(row.EventID) == 0 || remaining[row.BatchID] <= 0 {
					return ErrParquetBalanceConflict
				}
				remaining[row.BatchID]--
			}
			after = &page[len(page)-1].MeasurementKey
		}
	}
	return nil
}

func (c ParquetClaims) saveParquetGaps(pin ParquetRun, gaps []ParquetGap) error {
	return c.locked(&pin, func(tx *gorm.DB, _ ParquetJob, _ *ParquetRun, _ time.Time) error {
		return rdb.CreateChunked(tx, &gaps).Error
	})
}
