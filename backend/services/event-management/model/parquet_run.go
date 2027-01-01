// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"gorm.io/gorm"
)

// NextCycle is a UTC schedule boundary. ExportID is ParquetExport.Token.
type ParquetJob struct {
	TenantId      string `gorm:"primaryKey;size:128"`
	Incarnation   time.Time
	ExportID      string
	Revision      int64
	DestinationID string
	Schedule      string
	NextCycle     time.Time
}

const (
	ParquetHourly = "HOURLY"
	ParquetDaily  = "DAILY"

	// Slice 5 claims and retries ACTIVE in place, including after lease expiry.
	// Slices 7 and 13 park conflicting evidence in HOLD, blocking new work.
	// Slice 14 releases the slot only after verified root settlement.
	ParquetRunActive    = "ACTIVE"
	ParquetRunHold      = "HOLD"
	ParquetRunPublished = "PUBLISHED"
)

// Pin the job identity here too. Recovery must never follow a replacement job.
type ParquetRun struct {
	TenantId      string `gorm:"primaryKey;size:128"`
	RunID         string `gorm:"primaryKey"`
	Incarnation   time.Time
	ExportID      string
	Revision      int64
	DestinationID string
	Cycle         time.Time
	// Part numbers the runs of one cycle, from zero: one run is bounded, a cycle's backlog is not.
	Part       int
	State      string
	LeaseOwner string
	Epoch      int64
	LeaseUntil time.Time
	NextRetry  *time.Time
	ErrorClass string
	CreatedAt  time.Time
	FinishedAt *time.Time
}

func (r *ParquetRun) BeforeCreate(*gorm.DB) error {
	if r.RunID == "" {
		r.RunID = core.RandomHexToken() + core.RandomHexToken()
	}
	return nil
}

// The marker key alone determines ownership, even across lease takeovers.
type ParquetRunMarker struct {
	TenantId string `gorm:"primaryKey;size:128"`
	ExportID string `gorm:"primaryKey"`
	BatchID  int64  `gorm:"primaryKey;autoIncrement:false"`
	RunID    string
}

func (ParquetJob) AuditExempt() bool       { return true }
func (ParquetRun) AuditExempt() bool       { return true }
func (ParquetRunMarker) AuditExempt() bool { return true }
