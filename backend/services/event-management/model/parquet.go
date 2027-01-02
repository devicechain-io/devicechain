// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
)

type ParquetExport struct {
	action        string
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

func parquetLockTimeout(tx *gorm.DB) error {
	if tx.Dialector.Name() == "sqlite" {
		return nil
	}
	return tx.Exec("SET LOCAL lock_timeout = '500ms'").Error
}
func (e ParquetExport) AuditLabel() string {
	action := e.Delivery
	if e.action != "" {
		action = e.action
	}
	return fmt.Sprintf("%s revision=%d enrollment=%d", action, e.Revision, e.Generation)
}
