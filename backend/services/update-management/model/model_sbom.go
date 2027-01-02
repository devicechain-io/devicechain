// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import "time"

// SBOMRevision pins the exact uploaded bytes to the immutable artifact row.
type SBOMRevision struct {
	TenantId        string    `gorm:"primaryKey;size:128;not null;index:ix_sbom_artifact,priority:1"`
	Revision        string    `gorm:"primaryKey;size:128;not null"`
	ArtifactID      uint      `gorm:"not null;index:ix_sbom_artifact,priority:2"`
	ArtifactDigest  string    `gorm:"not null;size:71"`
	BlobRef         string    `gorm:"not null;size:512"`
	Digest          string    `gorm:"not null;size:71"`
	SizeBytes       int64     `gorm:"not null"`
	Format          string    `gorm:"not null;size:32"`
	ParserVersion   string    `gorm:"not null;size:64"`
	UploadedBy      string    `gorm:"not null;size:256"`
	UploadedAt      time.Time `gorm:"not null;index:ix_sbom_artifact,priority:3"`
	ComponentCount  int       `gorm:"not null"`
	IdentifiedCount int       `gorm:"not null"`
}

// SBOMComponent keeps the input position even for repeated or unidentifiable entries.
type SBOMComponent struct {
	TenantId        string  `gorm:"primaryKey;size:128;not null;index:ix_sbom_package,priority:1"`
	Revision        string  `gorm:"primaryKey;size:128;not null;index:ix_sbom_package,priority:2"`
	Ordinal         int     `gorm:"primaryKey;autoIncrement:false;not null"`
	Name            string  `gorm:"not null;size:1024"`
	Version         string  `gorm:"not null;size:1024"`
	PackageURL      *string `gorm:"size:1024;index:ix_sbom_package,priority:3"`
	UnmatchedReason string  `gorm:"not null;size:64"`
}

// SBOMHead selects one current revision per artifact.
type SBOMHead struct {
	TenantId   string `gorm:"primaryKey;size:128;not null"`
	ArtifactID uint   `gorm:"primaryKey;autoIncrement:false;not null"`
	Revision   string `gorm:"not null;size:128"`
}

// SBOMFeedGeneration identifies a complete offline snapshot, including an empty one.
type SBOMFeedGeneration struct {
	TenantId    string    `gorm:"primaryKey;size:128;not null"`
	Generation  int64     `gorm:"primaryKey;autoIncrement:false;not null"`
	Source      string    `gorm:"not null;size:1024"`
	Revision    string    `gorm:"not null;size:1024"`
	Digest      string    `gorm:"not null;size:71"`
	PublishedAt time.Time `gorm:"not null"`
	ImportedAt  time.Time `gorm:"not null"`
	ImportedBy  string    `gorm:"not null;size:256"`
	PairCount   int       `gorm:"not null"`
}

// SBOMAdvisoryPair joins an exact canonical package URL to a primary advisory ID.
type SBOMAdvisoryPair struct {
	TenantId    string    `gorm:"primaryKey;size:128;not null"`
	Generation  int64     `gorm:"primaryKey;autoIncrement:false;not null"`
	PackageURL  string    `gorm:"primaryKey;size:1024;not null"`
	AdvisoryID  string    `gorm:"primaryKey;size:1024;not null"`
	Aliases     string    `gorm:"type:text;not null"` // JSON array
	Revision    string    `gorm:"not null;size:1024"`
	PublishedAt time.Time `gorm:"not null"`
	Severity    string    `gorm:"not null;size:64"`
	Fix         *string   `gorm:"size:1024"`
}

// SBOMFeedHead switches all readers of a tenant to the same generation.
type SBOMFeedHead struct {
	TenantId    string    `gorm:"primaryKey;size:128;not null"`
	Generation  int64     `gorm:"not null"`
	ActivatedAt time.Time `gorm:"not null"`
}

// SBOMImportAttempt records admission and the redacted outcome independently of activation.
// A non-null deadline holds the tenant's only slot until completion or reclamation.
type SBOMImportAttempt struct {
	TenantId      string    `gorm:"primaryKey;size:128;not null;uniqueIndex:uix_sbom_lease,where:lease_until IS NOT NULL"`
	RequestID     string    `gorm:"primaryKey;size:128;not null"`
	TenantEpoch   time.Time `gorm:"not null"`
	Kind          string    `gorm:"not null;size:32"`
	Actor         string    `gorm:"not null;size:256"`
	StartedAt     time.Time `gorm:"not null"`
	LeaseUntil    *time.Time
	ReservedBytes int64  `gorm:"not null"`
	State         string `gorm:"not null;size:32"`
	RejectionCode string `gorm:"not null;size:64"`
	FinishedAt    *time.Time
	LeaseID       string `gorm:"type:text"`
	BodyDigest    string `gorm:"type:text"`
}

// SBOMFindingPage replaces the previous comparison for an artifact atomically.
// Page one is the completion record even when the comparison found nothing.
type SBOMFindingPage struct {
	TenantId   string    `gorm:"primaryKey;size:128;not null"`
	ArtifactID uint      `gorm:"primaryKey;autoIncrement:false;not null"`
	Number     int32     `gorm:"primaryKey;autoIncrement:false;not null"`
	Snapshot   string    `gorm:"not null;size:192"`
	Exact      int32     `gorm:"not null"`
	Possible   int32     `gorm:"not null"`
	Items      []Finding `gorm:"type:text;serializer:json;not null"`
}

// AuditExempt: these rows are a cache of a comparison, rewritten when somebody READS the findings,
// so journaling them would record a reader as the author of a change.
func (SBOMFindingPage) AuditExempt() bool { return true }
