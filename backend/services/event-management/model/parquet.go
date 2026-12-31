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
	"gorm.io/gorm/clause"
)

type ParquetExport struct {
	TenantId      string `gorm:"primaryKey;size:128"`
	Token         string
	Enabled       bool
	CoverageStart time.Time
	Revision      int64
	Incarnation   time.Time
	Delivery      string
	Generation    int64 // enrollment revision, pinned by the job and its runs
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

type ParquetOptions struct {
	Schedule string // used only on enrollment
	Paused   bool

	ConfirmRestore bool // explicitly abandon unsent work at the held revision
}

// SetParquetExport excludes a purge and other changes by the table lock, and inserts
// by the lock the statement trigger shares. Writers read the committed state
// after taking that lock, even when the INSERT started before enrollment.
// Coverage starts at commit. The timestamp labels that boundary for display.
// Only tagged membership can establish coverage of late or historical rows.
func (a *Api) SetParquetExport(ctx context.Context, incarnation time.Time, revision int64, enabled bool, options ...ParquetOptions) (ParquetExport, error) {
	delivery, schedule := ParquetDraining, ParquetHourly
	if len(options) > 1 || (!enabled && len(options) == 1 && options[0].Paused) {
		return ParquetExport{}, ErrParquetState
	}
	if len(options) == 1 && options[0].ConfirmRestore {
		if enabled {
			return ParquetExport{}, ErrParquetState
		}
		delivery = ParquetClosed
	} else if enabled {
		delivery = ParquetActive
		if len(options) == 1 {
			if options[0].Schedule != "" {
				schedule = options[0].Schedule
			}
			if options[0].Paused {
				delivery = ParquetPaused
			}
		}
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" || core.IsSystemContext(ctx) {
		return ParquetExport{}, core.ErrNoTenant
	}
	if delivery == ParquetActive && !a.ParquetExportEnabled {
		return ParquetExport{}, ErrParquetDisabled
	}
	ctx, cancel := context.WithTimeout(core.WithoutSystemContext(ctx), 5*time.Second)
	defer cancel()
	for {
		export, err := a.changeParquetPage(ctx, tenant, incarnation, revision, delivery, schedule)
		if err != nil || export.Delivery != ParquetRestoreHold {
			return export, err
		}
	}
}

// A large confirmation can outlive the request. Each committed page leaves
// capture and delivery fenced. A retry rechecks the incarnation and revision
// before continuing from the first remaining marker.
func (a *Api) changeParquetPage(ctx context.Context, tenant string, incarnation time.Time, revision int64, delivery, schedule string) (ParquetExport, error) {
	export := ParquetExport{TenantId: tenant, Incarnation: incarnation, Delivery: ParquetClosed}
	err := a.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
		// SQLite fixtures exercise the state transaction without the PostgreSQL triggers.
		if tx.Dialector.Name() != "sqlite" {
			if err := tx.Exec(`LOCK TABLE "event-management".parquet_exports IN SHARE ROW EXCLUSIVE MODE`).Error; err != nil {
				return err
			}
			if err := lockParquetWriters(tx); err != nil {
				return err
			}
		}
		if delivery == ParquetActive && tx.Dialector.Name() != "sqlite" {
			if err := requireParquetCapture(tx); err != nil {
				return err
			}
		}
		result := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "NOWAIT"}).Where("tenant_id = ?", tenant).Find(&export)
		if result.Error != nil {
			return result.Error
		}
		fresh, _ := rdb.ObserveFreshTenantIncarnation(ctx)
		epoch, err := usageTenantEpoch(tx.WithContext(fresh), tenant)
		if err != nil {
			return err
		}
		if !epoch.Equal(incarnation) || !export.Incarnation.Equal(epoch) {
			export = ParquetExport{}
			return ErrParquetRevision
		}
		if revision != export.Revision {
			return ErrParquetRevision
		}
		return export.change(tx, delivery, schedule)
	})
	if err != nil && !errors.Is(err, ErrParquetRevision) && !errors.Is(err, ErrParquetState) {
		return ParquetExport{}, err
	}
	return export, err
}
