// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

// Root construction and settlement must accept exactly the same evidence
// for each batch. Both callers hold the job lock throughout the walk.
func checkedParquetPages(tx *gorm.DB, pin ParquetRun, after *int64, visit func(parquetBalancePage) error) error {
	var used int64
	for {
		var page parquetBalancePage
		if err := page.load(tx, pin, after); err != nil {
			return err
		}
		if len(page.ids) == 0 { // the page before was the last one, and full
			break
		}
		for i, link := range page.results {
			marker := page.markers[i]
			gap, present := page.saved[link.BatchID]
			if link.ExportID != pin.ExportID || marker.BatchID != link.BatchID || marker.Count <= 0 ||
				link.Found < 0 || link.Found > marker.Count || link.NewRows < 0 || link.NewRows > link.Found ||
				link.AlreadyPublished != link.Found-link.NewRows {
				return ErrParquetBalanceConflict
			}
			missing := marker.Count - link.Found
			if missing != gap.Missing || present && (missing == 0 || gap.Reason != parquetSourceMissing ||
				gap.Expected != marker.Count || gap.NewRows != link.NewRows || gap.AlreadyPublished != link.AlreadyPublished ||
				!gap.Earliest.Equal(marker.Earliest) || !gap.Latest.Equal(marker.Latest)) {
				return ErrParquetBalanceConflict
			}
		}
		used += int64(len(page.saved))
		if err := visit(page); err != nil {
			return err
		}
		if len(page.ids) < rdb.KeyBatchSize {
			break
		}
		after = &page.ids[len(page.ids)-1]
	}
	var total int64
	if err := tx.Model(&ParquetGap{}).Where("tenant_id = ? AND run_id = ?", pin.TenantId, pin.RunID).Count(&total).Error; err != nil {
		return err
	}
	if used != total {
		return ErrParquetBalanceConflict
	}
	return nil
}
