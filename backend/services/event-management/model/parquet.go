// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rolloutfence"
	"gorm.io/gorm"
)

type ParquetExport struct {
	TenantId      string `gorm:"primaryKey;size:128"`
	Token         string
	Enabled       bool
	CoverageStart time.Time
	Revision      int64
	Incarnation   time.Time
}

type ParquetMarker struct {
	TenantId string `gorm:"primaryKey;size:128"`
	ExportID string `gorm:"primaryKey"`
	BatchID  int64  `gorm:"primaryKey;autoIncrement:false"`
	Earliest time.Time
	Latest   time.Time
	Count    int64
}

func (ParquetMarker) AuditExempt() bool { return true }

var (
	ErrParquetDisabled    = errors.New("Parquet export disabled")
	ErrParquetWriterFloor = errors.New("Parquet batch writer floor required")
	ErrParquetRevision    = errors.New("stale Parquet export revision or tenant incarnation")
)

// Level one requires stamping even after a restart. Only the rollout coordinator
// can raise this separate capability after draining every incompatible writer.
// The replay protocol level says nothing about measurement batch capture.
func (a *Api) requireParquetWriters(ctx context.Context) error {
	if a.ParquetControl == nil || a.RDB.Microservice == nil {
		return ErrParquetWriterFloor
	}
	ledger, err := rolloutfence.NewLedger(a.ParquetControl, a.RDB.Microservice.InstanceId, rolloutfence.DefaultHeartbeatLifetime)
	if err != nil {
		return err
	}
	reader := ledger.NewReader()
	if err := reader.Refresh(ctx); err != nil {
		return err
	}
	if !reader.Allows(map[string]int64{"event-management-parquet": 1}) {
		return ErrParquetWriterFloor
	}
	return nil
}

func exportLockKey(tenant string) int64 {
	return rdb.AdvisoryLockKey("event-management/export/tenant/" + tenant)
}

// SetParquetExport compares the caller's tenant erasure epoch and revision
// (zero for a first enrollment). Writers take the same key shared before
// reading enrollment in a subsequent READ COMMITTED statement, even if absent.
// Coverage starts at commit. The timestamp labels that boundary for display.
// Only tagged membership can establish coverage of late or historical rows.
func (a *Api) SetParquetExport(ctx context.Context, incarnation time.Time, revision int64, enabled bool) (ParquetExport, error) {
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" {
		return ParquetExport{}, core.ErrNoTenant
	}
	if enabled && !a.ParquetExportEnabled {
		return ParquetExport{}, ErrParquetDisabled
	}
	ctx, cancel := context.WithTimeout(core.WithoutSystemContext(ctx), 5*time.Second)
	defer cancel()
	var export ParquetExport
	err := a.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		key := exportLockKey(tenant)
		if err := tx.Exec("SELECT pg_advisory_xact_lock(?)", key).Error; err != nil {
			return err
		}
		if enabled {
			if err := a.requireParquetWriters(ctx); err != nil {
				return err
			}
		}
		result := tx.Where("tenant_id = ?", tenant).Limit(1).Find(&export)
		if result.Error != nil {
			return result.Error
		}
		if revision != export.Revision || (result.RowsAffected != 0 && !export.Incarnation.Equal(incarnation)) {
			return ErrParquetRevision
		}
		// A first enrollment has no row to lock against the purge's DELETE.
		// Only this rare operation needs to exclude it across the epoch read.
		if enabled && result.RowsAffected == 0 {
			if err := tx.Exec(`LOCK TABLE "event-management".parquet_exports IN SHARE ROW EXCLUSIVE MODE NOWAIT`).Error; err != nil {
				return err
			}
		}
		epoch, err := usageTenantEpoch(tx, tenant)
		if err != nil {
			return err
		}
		if !epoch.Equal(incarnation) {
			return ErrParquetRevision
		}
		if export.Enabled == enabled {
			return nil
		}
		export.Enabled = enabled
		export.Revision++
		if enabled {
			export.Token = core.RandomHexToken() + core.RandomHexToken()
			export.CoverageStart, err = rdb.WallNow(tx, time.Now)
			if err != nil {
				return err
			}
		}
		if result.RowsAffected == 0 {
			export.TenantId = tenant
			export.Incarnation = epoch
			return tx.Create(&export).Error
		}
		update := tx.Model(&export).Where("revision = ?", revision).
			Select("enabled", "token", "coverage_start", "revision").Updates(&export)
		if update.Error == nil && update.RowsAffected != 1 {
			return ErrParquetRevision
		}
		return update.Error
	})
	if err != nil {
		return ParquetExport{}, err
	}
	return export, nil
}
