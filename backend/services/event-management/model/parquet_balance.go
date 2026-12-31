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

// BalanceParquet reconciles the completed scan's committed counters.
// A successor validates saved gaps and rechecks only outstanding deficits.
func (api *Api) BalanceParquet(ctx context.Context, pin ParquetRun) error {
	claims := ParquetClaims{DB: api.RDB.DB(ctx)}
	err := api.balanceMarkers(ctx, claims, pin)
	if errors.Is(err, ErrParquetBalanceConflict) {
		err = claims.Transition(pin, ParquetRunHold, nil, "CONFLICT")
		if err == nil {
			return ErrParquetBalanceConflict
		}
	}
	switch {
	case err == nil, errors.Is(err, ErrParquetPart), errors.Is(err, ErrParquetLeaseLost), errors.Is(err, core.ErrNoTenant):
		return err
	case errors.Is(err, ErrMeasurementTimeout):
		return errors.Join(ErrParquetBalanceRetry, ErrMeasurementTimeout)
	default:
		return ErrParquetBalanceRetry
	}
}

// ParquetBatchKeys restricts a query to a nonempty, ascending page. The
// explicit range bounds the index scan even without column statistics.
// The exact keys exclude interleaved batches inside that range.
func ParquetBatchKeys(q *gorm.DB, ids []int64) *gorm.DB {
	return q.Where("batch_id >= ? AND batch_id <= ? AND batch_id IN ?", ids[0], ids[len(ids)-1], ids)
}

type parquetBalancePage struct {
	ids     []int64
	results []ParquetResult
	markers []ParquetMarker
	saved   map[int64]ParquetGap
}

// Membership is fixed, so a batch key suffices for an internal seek. Release
// the job and connection before opening any measurement snapshots.
func (c ParquetClaims) loadBalancePage(pin ParquetRun, after *int64, page *parquetBalancePage) error {
	return c.partTxn(pin, func(tx *gorm.DB, progress *ParquetProgress) error {
		if !progress.ScanComplete {
			return ErrParquetPart
		}
		if err := progress.noFrozenPart(tx); err != nil {
			return err
		}
		return page.load(tx, pin, after)
	})
}

// BatchPage seeks within fixed run membership using the export's primary key.
func (pin ParquetRun) BatchPage(tx *gorm.DB, after *int64) *gorm.DB {
	q := tx.Where("tenant_id = ? AND export_id = ? AND run_id = ?", pin.TenantId, pin.ExportID, pin.RunID)
	if after != nil {
		q = q.Where("batch_id > ?", *after)
	}
	return q.Model(&ParquetResult{}).Order("batch_id").Limit(rdb.KeyBatchSize)
}

func (page *parquetBalancePage) load(tx *gorm.DB, pin ParquetRun, after *int64) error {
	if err := pin.BatchPage(tx, after).Find(&page.results).Error; err != nil || len(page.results) == 0 {
		return err
	}
	page.ids = make([]int64, len(page.results))
	for i, result := range page.results {
		page.ids[i] = result.BatchID
	}
	markers := tx.Where("tenant_id = ? AND export_id = ?", pin.TenantId, pin.ExportID)
	if err := ParquetBatchKeys(markers, page.ids).Order("batch_id").Find(&page.markers).Error; err != nil {
		return err
	}
	if len(page.markers) != len(page.results) {
		return ErrParquetBalanceConflict
	}
	gaps := tx.Where("tenant_id = ? AND run_id = ?", pin.TenantId, pin.RunID)
	var saved []ParquetGap
	if err := ParquetBatchKeys(gaps, page.ids).Order("batch_id").Find(&saved).Error; err != nil {
		return err
	}
	page.saved = make(map[int64]ParquetGap, len(saved))
	for _, gap := range saved {
		page.saved[gap.BatchID] = gap
	}
	return nil
}

func (api *Api) balanceMarkers(ctx context.Context, c ParquetClaims, pin ParquetRun) error {
	var after *int64
	for {
		var page parquetBalancePage
		if err := c.loadBalancePage(pin, after, &page); err != nil {
			return err
		}
		results, markers := page.results, page.markers
		if after == nil && len(results) == 0 {
			return ErrParquetBalanceConflict
		}
		for i, m := range markers {
			n := results[i]
			if n.ExportID != pin.ExportID || n.BatchID != m.BatchID || m.Count <= 0 || m.Latest.Before(m.Earliest) ||
				n.Found < 0 || n.Found > m.Count || n.NewRows < 0 || n.NewRows > n.Found ||
				n.AlreadyPublished != n.Found-n.NewRows {
				return ErrParquetBalanceConflict
			}
			missing := m.Count - n.Found
			if g, ok := page.saved[m.BatchID]; ok {
				if g.Expected != m.Count || !g.Earliest.Equal(m.Earliest) || !g.Latest.Equal(m.Latest) ||
					g.NewRows != n.NewRows || g.AlreadyPublished != n.AlreadyPublished ||
					g.Missing != missing || missing == 0 || g.Reason != parquetSourceMissing {
					return ErrParquetBalanceConflict
				}
				continue
			}
			if missing == 0 {
				continue
			}
			// Even one page can contain a thousand disjoint primary reads.
			// Commit each marker before risking the next read on this lease.
			if err := api.confirmParquetGap(ctx, m, n.Found); err != nil {
				return err
			}
			gap := ParquetGap{
				TenantId: pin.TenantId, RunID: pin.RunID, BatchID: m.BatchID,
				Earliest: m.Earliest, Latest: m.Latest, Expected: m.Count,
				NewRows: n.NewRows, AlreadyPublished: n.AlreadyPublished,
				Missing: missing, Reason: parquetSourceMissing,
			}
			if err := c.saveParquetGap(pin, gap); err != nil {
				return err
			}
		}
		if len(results) < rdb.KeyBatchSize {
			return nil
		}
		after = &results[len(results)-1].BatchID
	}
}

// The primary can lose more rows to retention after the part checkpoint.
// A surviving row beyond that checkpoint's counts needs investigation.
func (api *Api) confirmParquetGap(ctx context.Context, m ParquetMarker, remaining int64) error {
	// Cover the inclusive interval even when the chunk catalog is empty.
	span := ChunkRange{m.Earliest, m.Latest.Add(time.Microsecond)}
	windows, err := PlanWindows([]ParquetMarker{m}, []ChunkRange{span})
	if err != nil {
		return ErrParquetBalanceConflict
	}
	for i := 0; i < len(windows); i++ {
		w := windows[i]
		var after *MeasurementKey
		for {
			page, err := api.ReadMeasurementPage(ctx, w, after, rdb.KeyBatchSize, 8<<20)
			// The deficit is per marker, so disjoint suffixes can run in
			// any order. Only the left side retains this page's strict seek.
			if errors.Is(err, ErrMeasurementTimeout) && ctx.Err() == nil {
				if left, right, ok := w.Halve(after); ok {
					w = left
					windows = append(windows, right)
					continue
				}
			}
			if err != nil {
				var large *MeasurementTooLarge
				if errors.As(err, &large) || errors.Is(err, errMeasurementChanged) {
					return ErrParquetBalanceConflict
				}
				return err
			}
			if len(page) == 0 {
				break
			}
			for _, row := range page {
				if row.BatchID != m.BatchID || row.TenantID != m.TenantId || row.OccurredTime.Before(m.Earliest) ||
					row.OccurredTime.After(m.Latest) || len(row.PayloadID) == 0 ||
					len(row.EventID) == 0 || remaining <= 0 {
					return ErrParquetBalanceConflict
				}
				remaining--
			}
			after = &page[len(page)-1].MeasurementKey
		}
	}
	return nil
}

func (c ParquetClaims) saveParquetGap(pin ParquetRun, gap ParquetGap) error {
	return c.partTxn(pin, func(tx *gorm.DB, _ *ParquetProgress) error {
		return wroteOne(tx.Create(&gap))
	})
}
