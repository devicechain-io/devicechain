// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package affinity

import "time"

// SourceDedupRow and SourceDispositionRow are the live shapes of the two tenant-bearing affinity
// ledgers. The relay and the purge address them with raw SQL, so no code path needs them as gorm
// models; they are declared so the tenant-table set the repository's raw-SQL guard derives from
// models (backend/tools/rdbguard) includes both tables, and every raw statement over them has to
// be read and allow-listed with the reason its tenant predicate holds.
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
