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
	ErrParquetDisabled = errors.New("Parquet export disabled")
	ErrParquetCapture  = errors.New("Parquet capture triggers missing, disabled or outdated")
	ErrParquetRevision = errors.New("stale Parquet export revision or tenant incarnation")
)

// SetParquetExport excludes a purge and other changes by the table lock, and inserts
// by the lock the statement trigger shares. Writers read the committed state
// after taking that lock, even when the INSERT started before enrollment.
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
		if err := tx.Exec(`LOCK TABLE "event-management".parquet_exports IN SHARE ROW EXCLUSIVE MODE`).Error; err != nil {
			return err
		}
		if err := lockParquetWriters(tx); err != nil {
			return err
		}
		if enabled {
			if err := requireParquetCapture(tx); err != nil {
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
