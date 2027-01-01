// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"time"
)

type ParquetPart struct {
	TenantId                  string `gorm:"primaryKey"`
	RunID                     string `gorm:"primaryKey"`
	Kind                      string `gorm:"primaryKey"`
	Ordinal                   int64  `gorm:"primaryKey;autoIncrement:false"`
	State                     string
	Day                       time.Time
	WindowStart, WindowEnd    time.Time
	After                     *MeasurementKey `gorm:"embedded;embeddedPrefix:after_"`
	First                     MeasurementKey  `gorm:"embedded;embeddedPrefix:first_"`
	Last                      MeasurementKey  `gorm:"embedded;embeddedPrefix:last_"`
	EncoderVersion, ObjectKey string
	Length                    int64
	SHA256                    []byte `gorm:"column:sha256"`
	RowCount                  int64
	Deltas                    []byte
}

func (ParquetPart) AuditExempt() bool { return true }
