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
		if err := root.settleMarkers(tx, *run); err != nil {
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

// Retire each checked page inside Settle's transaction. Any discrepancy,
// including a short delete or a late lease loss, rolls back every page.
func (r ParquetProgress) settleMarkers(tx *gorm.DB, pin ParquetRun) error {
	var count, fresh, prior, missing int64
	err := checkedParquetPages(tx, pin, nil, func(page parquetBalancePage) error {
		for i, link := range page.results {
			count++
			fresh += link.NewRows
			prior += link.AlreadyPublished
			missing += page.markers[i].Count - link.Found
			if fresh < 0 || prior < 0 || missing < 0 {
				return ErrParquetBalanceConflict
			}
		}
		q := tx.Where("tenant_id = ? AND export_id = ? AND assigned", pin.TenantId, pin.ExportID)
		markers := ParquetBatchKeys(q, page.ids).Delete(&ParquetMarker{})
		if markers.Error != nil {
			return markers.Error
		}
		if markers.RowsAffected != int64(len(page.ids)) {
			return ErrParquetBalanceConflict
		}
		return nil
	})
	if err != nil {
		return err
	}
	if count != r.MarkerCount || fresh != r.NewRows || prior != r.AlreadyPublished || missing != r.Missing {
		return ErrParquetBalanceConflict
	}
	var parts struct{ Pending, DataRows int64 }
	err = tx.Model(&ParquetPart{}).Where("tenant_id = ? AND run_id = ?", r.TenantId, r.RunID).
		Select(`COUNT(CASE WHEN state = 'FROZEN' THEN 1 END) AS pending,
			COALESCE(SUM(CASE WHEN state = 'VERIFIED' AND kind = 'DATA' THEN row_count END), 0) AS data_rows`).Scan(&parts).Error
	if err != nil {
		return err
	}
	if parts.Pending != 0 || parts.DataRows != r.NewRows {
		return ErrParquetBalanceConflict
	}
	links := tx.Where("tenant_id = ? AND export_id = ? AND run_id = ?", r.TenantId, pin.ExportID, r.RunID).Delete(&ParquetRunMarker{})
	if links.Error != nil {
		return links.Error
	}
	if links.RowsAffected != r.MarkerCount {
		return ErrParquetBalanceConflict
	}
	return nil
}
