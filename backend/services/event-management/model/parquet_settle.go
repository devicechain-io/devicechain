// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"crypto/sha256"
	"errors"
	"slices"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"gorm.io/gorm"
)

// Settle publishes a frozen run after the caller verified the exact root in
// storage. The job and run locks serialize membership and progress with
// takeover. locked checks the lease again after both potentially slow deletes.
func (c ParquetClaims) Settle(pin ParquetRun, key string, digest [sha256.Size]byte, length int64) error {
	if _, nested := c.DB.Statement.ConnPool.(gorm.TxCommitter); nested {
		return ErrParquetPart
	}
	if key == "" || length <= 0 {
		return ErrParquetPart
	}
	err := c.locked(&pin, func(tx *gorm.DB, _ ParquetJob, run *ParquetRun, now time.Time) error {
		var root ParquetProgress
		if err := tx.Where("tenant_id = ? AND run_id = ?", run.TenantId, run.RunID).Take(&root).Error; err != nil {
			return err
		}
		if !root.ScanComplete || !root.matchesReceipt(key, digest, length) || root.MarkerCount <= 0 ||
			int64(len(root.RootBytes)) != length || sha256.Sum256(root.RootBytes) != digest {
			return ErrParquetPart
		}
		if err := root.checkSettlement(tx, run.ExportID); err != nil {
			return err
		}
		if err := root.retireMarkers(tx, run.ExportID); err != nil {
			return err
		}
		return root.saveProgress(tx, map[string]any{
			"state": ParquetRunPublished, "finished_at": now, "root_bytes": nil,
			"lease_owner": "", "lease_until": now, "next_retry": nil, "error_class": "",
		})
	})
	if !errors.Is(err, ErrParquetLeaseLost) {
		return err
	}

	// A lost commit answer can arrive after the next run has taken the
	// slot. Only the immutable receipt of this exact run can answer it.
	ctx := c.DB.Statement.Context
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant != pin.TenantId || core.IsSystemContext(ctx) {
		return err
	}
	var published ParquetProgress
	res := c.DB.Select("root_key", "root_sha256", "root_length").
		Where("tenant_id = ? AND run_id = ? AND export_id = ? AND incarnation = ?", tenant, pin.RunID, pin.ExportID, pin.Incarnation).
		Where("revision = ? AND destination_id = ? AND state = ?", pin.Revision, pin.DestinationID, ParquetRunPublished).
		Find(&published)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 || !published.matchesReceipt(key, digest, length) {
		return err
	}
	return nil
}

func (r ParquetProgress) matchesReceipt(key string, digest [sha256.Size]byte, length int64) bool {
	return r.RootKey == key && r.RootLength == length && slices.Equal(r.RootSHA256, digest[:])
}

// Filter out every unbalanced batch before counting. The membership key
// makes the join one-to-one. A surplus cannot offset another batch's loss.
func (r ParquetProgress) checkSettlement(tx *gorm.DB, export string) error {
	var totals struct {
		Markers, Gaps, NewRows, AlreadyPublished, Missing int64
	}
	err := tx.Model(&ParquetRunMarker{}).
		Joins(`JOIN parquet_markers m ON m.tenant_id = parquet_run_markers.tenant_id AND m.export_id = parquet_run_markers.export_id AND m.batch_id = parquet_run_markers.batch_id
			LEFT JOIN parquet_gaps g ON g.tenant_id = parquet_run_markers.tenant_id AND g.run_id = parquet_run_markers.run_id AND g.batch_id = parquet_run_markers.batch_id`).
		Where("parquet_run_markers.tenant_id = ? AND parquet_run_markers.run_id = ? AND parquet_run_markers.export_id = ? AND m.assigned", r.TenantId, r.RunID, export).
		Where(`parquet_run_markers.new_rows >= 0 AND parquet_run_markers.already_published >= 0 AND parquet_run_markers.found <= m.count
			AND parquet_run_markers.found - parquet_run_markers.new_rows = parquet_run_markers.already_published AND parquet_run_markers.found >= 0
			AND ((g.batch_id IS NULL AND parquet_run_markers.found = m.count) OR
				(g.reason = ? AND g.expected = m.count AND g.earliest = m.earliest AND g.latest = m.latest
				AND g.new_rows = parquet_run_markers.new_rows AND g.already_published = parquet_run_markers.already_published
				AND g.missing > 0 AND g.missing = m.count - parquet_run_markers.found))`, parquetSourceMissing).
		Select(`COUNT(*) AS markers, COUNT(g.batch_id) AS gaps, SUM(parquet_run_markers.new_rows) AS new_rows,
			SUM(parquet_run_markers.already_published) AS already_published, COALESCE(SUM(g.missing), 0) AS missing`).Scan(&totals).Error
	if err != nil {
		return err
	}
	if totals.Markers != r.MarkerCount || totals.NewRows != r.NewRows ||
		totals.AlreadyPublished != r.AlreadyPublished || totals.Missing != r.Missing {
		return ErrParquetBalanceConflict
	}
	var gaps int64
	if err := tx.Model(&ParquetGap{}).Where("tenant_id = ? AND run_id = ?", r.TenantId, r.RunID).Count(&gaps).Error; err != nil {
		return err
	}
	var parts struct{ Pending, DataRows int64 }
	err = tx.Model(&ParquetPart{}).Where("tenant_id = ? AND run_id = ?", r.TenantId, r.RunID).
		Select(`COUNT(CASE WHEN state = 'FROZEN' THEN 1 END) AS pending,
			COALESCE(SUM(CASE WHEN state = 'VERIFIED' AND kind = 'DATA' THEN row_count END), 0) AS data_rows`).Scan(&parts).Error
	if err != nil {
		return err
	}
	if gaps != totals.Gaps || parts.Pending != 0 || parts.DataRows != r.NewRows {
		return ErrParquetBalanceConflict
	}
	return nil
}

// One tenant/export-scoped semi-join and one membership delete for any
// run size. Count both effects before releasing the slot.
func (r ParquetProgress) retireMarkers(tx *gorm.DB, export string) error {
	ids := tx.Model(&ParquetRunMarker{}).Select("batch_id").
		Where("tenant_id = ? AND export_id = ? AND run_id = ?", r.TenantId, export, r.RunID)
	markers := tx.Where("tenant_id = ? AND export_id = ? AND assigned AND batch_id IN (?)", r.TenantId, export, ids).
		Delete(&ParquetMarker{})
	if markers.Error != nil {
		return markers.Error
	}
	links := tx.Where("tenant_id = ? AND export_id = ? AND run_id = ?", r.TenantId, export, r.RunID).Delete(&ParquetRunMarker{})
	if links.Error != nil {
		return links.Error
	}
	if markers.RowsAffected != r.MarkerCount || links.RowsAffected != r.MarkerCount {
		return ErrParquetBalanceConflict
	}
	return nil
}
