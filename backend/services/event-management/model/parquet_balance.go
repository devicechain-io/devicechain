// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"time"
)

// ParquetGap preserves the original inclusive marker interval and both
// verified survivor counts through source loss and lease takeover.
type ParquetGap struct {
	TenantId         string `gorm:"primaryKey;size:128"`
	RunID            string `gorm:"primaryKey"`
	BatchID          int64  `gorm:"primaryKey;autoIncrement:false"`
	Earliest         time.Time
	Latest           time.Time
	Expected         int64
	NewRows          int64
	AlreadyPublished int64
	Missing          int64
	Reason           string
}

func (ParquetGap) AuditExempt() bool { return true }
