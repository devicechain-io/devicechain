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

	ParquetRestoreHold = "RESTORE_HOLD" // reserved for recovery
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
	switch {
	case e.Delivery == ParquetClosed && !e.Enabled && delivery == ParquetActive && job.ExportID == "":
		if err := e.enroll(tx, schedule, option); err != nil {
			return err
		}
	case e.Delivery == ParquetActive, e.Delivery == ParquetPaused:
		if !e.Enabled || job.ExportID != e.Token || !job.Incarnation.Equal(e.Incarnation) || job.Revision != e.Generation {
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
