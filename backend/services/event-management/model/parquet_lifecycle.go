// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	ParquetActive   = "ACTIVE"
	ParquetPaused   = "PAUSED"
	ParquetDraining = "DRAINING"
	ParquetClosed   = "CLOSED"

	ParquetRestoreHold = "RESTORE_HOLD"
)

var ErrParquetState = errors.New("Parquet delivery change refused")

// The export row serializes administrators. The job serializes membership,
// leases and settlement. Its revision stays pinned until the job is deleted.
func (e *ParquetExport) change(tx *gorm.DB, delivery, schedule string, option ParquetOptions) error {
	lock := clause.Locking{Strength: "UPDATE"}
	var job ParquetJob
	if err := tx.Clauses(lock).Where("tenant_id = ?", e.TenantId).Find(&job).Error; err != nil {
		return err
	}
	var held ParquetRun
	abandon := delivery == ParquetClosed && option.Action == "ABANDON" && e.Delivery != ParquetRestoreHold
	retry := delivery == ParquetActive && (e.Delivery == ParquetPaused ||
		option.Action == "RESUME" && (e.Delivery == ParquetActive || e.Delivery == ParquetDraining))
	if abandon || retry {
		res := tx.Clauses(lock).Where("tenant_id = ? AND state = ?", e.TenantId, ParquetRunHold).Find(&held)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected > 1 || res.RowsAffected == 1 && !job.ownsRun(held) {
			return ErrParquetState
		}
	}
	switch {
	case e.Delivery == ParquetClosed && !e.Enabled && delivery == ParquetActive && job.ExportID == "":
		if err := e.enroll(tx, schedule, option); err != nil {
			return err
		}
	case abandon:
		if held.RunID == "" || job.ExportID == "" || !e.ownsJob(job) ||
			(e.Delivery != ParquetActive && e.Delivery != ParquetPaused && e.Delivery != ParquetDraining) ||
			e.Enabled != (e.Delivery != ParquetDraining) {
			return ErrParquetState
		}
		// Commit the writer fence before cleanup. Preserve the reviewed revision
		// through every page so a lost response can be retried.
		e.Enabled, e.Delivery = false, ParquetRestoreHold
		return tx.Model(e).Select("enabled", "delivery").Updates(e).Error
	case retry && e.Delivery != ParquetPaused:
		// Try a held run again. A running export keeps running, a stopped one keeps draining.
		if held.RunID == "" || !e.ownsJob(job) {
			return ErrParquetState
		}
		delivery = e.Delivery
	case e.Delivery == ParquetRestoreHold:
		if delivery != ParquetClosed || e.Enabled || job.ExportID == "" || !e.ownsJob(job) {
			return ErrParquetState
		}
		if more, err := abandonParquetPage(tx, job); err != nil || more {
			return err
		}
	case e.Delivery == ParquetActive, e.Delivery == ParquetPaused:
		if !e.Enabled || !e.ownsJob(job) {
			return ErrParquetState
		}
		if delivery == e.Delivery || (delivery != ParquetActive && delivery != ParquetPaused && delivery != ParquetDraining) {
			return ErrParquetState
		}
		if delivery == ParquetDraining {
			e.Enabled = false
		}
		if delivery == ParquetPaused {
			// Fence even a quick resume by the same pod. Preserve HOLD, retry,
			// frozen objects and the exact membership of the unfinished run.
			if err := tx.Model(&ParquetRun{}).Where("tenant_id = ? AND state = ?", e.TenantId, ParquetRunActive).
				Updates(map[string]any{"epoch": gorm.Expr("epoch + 1"), "lease_owner": "", "lease_until": time.Unix(0, 0).UTC()}).Error; err != nil {
				return err
			}
		}
	default:
		return ErrParquetState
	}
	if retry && held.RunID != "" {
		// HOLD released the lease. Keep the run, pinned evidence and membership.
		if err := tx.Model(&held).Updates(map[string]any{
			"state": ParquetRunActive, "next_retry": nil, "error_class": "",
		}).Error; err != nil {
			return err
		}
	}
	e.Delivery = delivery
	e.Revision++
	if e.Revision == 1 {
		return tx.Create(e).Error
	}
	res := tx.Model(e).Where("revision = ?", e.Revision-1).
		Select("enabled", "delivery", "token", "coverage_start", "revision", "generation").Updates(e)
	if res.Error == nil && res.RowsAffected != 1 {
		return ErrParquetRevision
	}
	return res.Error
}

func (e ParquetExport) ownsJob(job ParquetJob) bool {
	return job.ExportID == e.Token && job.Incarnation.Equal(e.Incarnation) && job.Revision == e.Generation
}

func (job ParquetJob) ownsRun(run ParquetRun) bool {
	return run.ExportID == job.ExportID && run.Incarnation.Equal(job.Incarnation) &&
		run.Revision == job.Revision && run.DestinationID == job.DestinationID
}

// Capture has stopped. Release the open slot only in the
// transaction that closes the export. Published runs retain their receipts.
func abandonParquetPage(tx *gorm.DB, job ParquetJob) (bool, error) {
	var run ParquetRun
	open := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("tenant_id = ? AND state <> ?", job.TenantId, ParquetRunPublished).Find(&run)
	if open.Error != nil {
		return false, open.Error
	}
	if open.RowsAffected != 0 {
		if !job.ownsRun(run) {
			return false, ErrParquetState
		}
		for _, row := range []any{&ParquetRunMarker{}, &ParquetGap{}} {
			ids := tx.Model(row).Select("batch_id").Where("tenant_id = ? AND run_id = ?", job.TenantId, run.RunID).
				Order("batch_id").Limit(rdb.KeyBatchSize)
			res := tx.Where("tenant_id = ? AND run_id = ? AND batch_id IN (?)", job.TenantId, run.RunID, ids).Delete(row)
			if res.Error != nil || res.RowsAffected == rdb.KeyBatchSize {
				return true, res.Error
			}
		}
		if err := tx.Where("tenant_id = ? AND run_id = ?", job.TenantId, run.RunID).Delete(&ParquetPart{}).Error; err != nil {
			return false, err
		}
		if err := tx.Delete(&run).Error; err != nil {
			return false, err
		}
	}
	page := tx.Model(&ParquetMarker{}).Select("batch_id").
		Where("tenant_id = ? AND export_id = ?", job.TenantId, job.ExportID).
		Order("batch_id").Limit(rdb.KeyBatchSize)
	removed := tx.Where("tenant_id = ? AND export_id = ? AND batch_id IN (?)", job.TenantId, job.ExportID, page).
		Delete(&ParquetMarker{})
	if removed.Error != nil || removed.RowsAffected == rdb.KeyBatchSize {
		return true, removed.Error
	}
	return false, tx.Delete(&job).Error
}

func (e *ParquetExport) enroll(tx *gorm.DB, schedule string, option ParquetOptions) error {
	var d ParquetDestination
	res := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("tenant_id = ?", e.TenantId).Find(&d)
	if res.Error != nil {
		return res.Error
	}
	if option.Action == "ENABLE" && d.Generation != option.Reviewed {
		return ErrParquetRevision
	}
	if res.RowsAffected != 1 || !d.Incarnation.Equal(e.Incarnation) || d.DestinationID == "" ||
		d.Generation <= 0 || d.ProbedGeneration != d.Generation {
		return ErrDestination
	}
	now, err := rdb.WallNow(tx, time.Now)
	if err != nil {
		return err
	}
	next, err := nextParquetCycle(schedule, now)
	if err != nil {
		return ErrParquetState
	}
	e.Token = core.RandomHexToken() + core.RandomHexToken()
	e.Enabled, e.CoverageStart, e.Generation = true, now.UTC(), e.Revision+1
	return tx.Create(&ParquetJob{TenantId: e.TenantId, Incarnation: e.Incarnation, ExportID: e.Token,
		Revision: e.Generation, DestinationID: d.DestinationID, Schedule: schedule, NextCycle: next}).Error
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
