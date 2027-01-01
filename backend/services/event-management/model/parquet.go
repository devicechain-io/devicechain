// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"time"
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
	ErrParquetCapture = errors.New("Parquet capture triggers missing, disabled or outdated")
)
