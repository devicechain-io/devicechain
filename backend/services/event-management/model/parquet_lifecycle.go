// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"

	"gorm.io/gorm"
)

const (
	ParquetActive   = "ACTIVE"
	ParquetPaused   = "PAUSED"
	ParquetDraining = "DRAINING"
	ParquetClosed   = "CLOSED"

	ParquetRestoreHold = "RESTORE_HOLD"
)

var ErrParquetState = errors.New("Parquet delivery change refused")

func (job ParquetJob) ownsRun(run ParquetRun) bool {
	return run.ExportID == job.ExportID && run.Incarnation.Equal(job.Incarnation) &&
		run.Revision == job.Revision && run.DestinationID == job.DestinationID
}

// The capture barrier has committed and the job is locked. An assigned
// marker still belongs to this export until verified settlement deletes it.
func closeParquetDrain(tx *gorm.DB, job ParquetJob) error {
	var marker ParquetMarker
	res := tx.Where("tenant_id = ? AND export_id = ?", job.TenantId, job.ExportID).Limit(1).Find(&marker)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 0 {
		return ErrParquetState
	}
	if err := tx.Delete(&job).Error; err != nil {
		return err
	}
	res = tx.Model(&ParquetExport{}).Where("tenant_id = ? AND token = ? AND delivery = ? AND NOT enabled",
		job.TenantId, job.ExportID, ParquetDraining).Updates(map[string]any{
		"delivery": ParquetClosed, "revision": gorm.Expr("revision + 1"),
	})
	if res.Error == nil && res.RowsAffected != 1 {
		return ErrParquetRevision
	}
	return res.Error
}
