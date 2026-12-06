// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package affinity

import "time"

// SourceDedupRow and SourceDispositionRow are the live shapes of the two tenant-bearing affinity
// ledgers. The writer uses SourceDedupRow through the tenant-scoped callbacks.
// The live shapes also let the raw-SQL guard verify the statements in the relay and eraser.
//
// They are NOT a migration snapshot: model.NewProjectionAffinitySchema owns the DDL.
type SourceDedupRow struct {
	SourceStream   string `gorm:"primaryKey"`
	SourceSeq      int64  `gorm:"primaryKey"`
	MemberIndex    int    `gorm:"primaryKey"`
	TenantId       string
	RoutingVersion int
	Bucket         int
	AppliedAt      time.Time
}

func (SourceDedupRow) TableName() string { return "projection_affinity_source_dedup" }

// AuditExempt: a dedup row is projection bookkeeping written once per applied member, like
// the projection rows it accompanies, not an operator mutation the journal records.
func (SourceDedupRow) AuditExempt() bool { return true }

type SourceDispositionRow struct {
	SourceStream string `gorm:"primaryKey"`
	SourceSeq    int64  `gorm:"primaryKey"`
	MemberIndex  int    `gorm:"primaryKey"`
	TenantId     string
	Disposition  string
	Detail       *string
	RecordedAt   time.Time
}

func (SourceDispositionRow) TableName() string { return "projection_affinity_source_dispositions" }
