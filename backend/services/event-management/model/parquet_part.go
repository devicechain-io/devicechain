// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"time"

	"gorm.io/gorm/schema"
)

var ErrParquetPart = errors.New("invalid Parquet part or progress")

// Narrow projections keep the claim and marker insert shapes compatible.
type ParquetProgress struct {
	TenantId                           string `gorm:"primaryKey"`
	RunID                              string `gorm:"primaryKey"`
	WindowStart, WindowEnd             time.Time
	Seek                               MeasurementKey `gorm:"embedded;embeddedPrefix:seek_"`
	ScanComplete                       bool
	NextOrdinal                        int64
	EncoderVersion                     string
	RootKey                            string
	RootBytes                          []byte
	Replay                             []byte
	RootSHA256                         []byte `gorm:"column:root_sha256"`
	RootLength, MarkerCount            int64
	NewRows, AlreadyPublished, Missing int64
}

type ParquetResult struct {
	ParquetRunMarker                 `gorm:"embedded"`
	Found, NewRows, AlreadyPublished int64
}

func (ParquetProgress) TableName(n schema.Namer) string { return n.TableName("parquet_runs") }
func (ParquetResult) TableName(n schema.Namer) string   { return n.TableName("parquet_run_markers") }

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
