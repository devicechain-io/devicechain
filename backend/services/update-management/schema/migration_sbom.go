// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(newSBOMSchema())

func newSBOMSchema() *gormigrate.Migration {
	// Frozen, including the type names. GORM derives each table under the
	// area's prefix. No foreign keys constrain older writers or purge order.
	type sbomRevision struct {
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

	type sbomComponent struct {
		TenantId        string  `gorm:"primaryKey;size:128;not null;index:ix_sbom_package,priority:1"`
		Revision        string  `gorm:"primaryKey;size:128;not null;index:ix_sbom_package,priority:2"`
		Ordinal         int     `gorm:"primaryKey;autoIncrement:false;not null"`
		Name            string  `gorm:"not null;size:1024"`
		Version         string  `gorm:"not null;size:1024"`
		PackageURL      *string `gorm:"size:1024;index:ix_sbom_package,priority:3"`
		UnmatchedReason string  `gorm:"not null;size:64"`
	}

	type sbomHead struct {
		TenantId   string `gorm:"primaryKey;size:128;not null"`
		ArtifactID uint   `gorm:"primaryKey;autoIncrement:false;not null"`
		Revision   string `gorm:"not null;size:128"`
	}

	type sbomFeedGeneration struct {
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

	type sbomAdvisoryPair struct {
		TenantId    string    `gorm:"primaryKey;size:128;not null"`
		Generation  int64     `gorm:"primaryKey;autoIncrement:false;not null"`
		PackageURL  string    `gorm:"primaryKey;size:1024;not null"`
		AdvisoryID  string    `gorm:"primaryKey;size:1024;not null"`
		Aliases     string    `gorm:"type:text;not null"`
		Revision    string    `gorm:"not null;size:1024"`
		PublishedAt time.Time `gorm:"not null"`
		Severity    string    `gorm:"not null;size:64"`
		Fix         *string   `gorm:"size:1024"`
	}

	type sbomFeedHead struct {
		TenantId    string    `gorm:"primaryKey;size:128;not null"`
		Generation  int64     `gorm:"not null"`
		ActivatedAt time.Time `gorm:"not null"`
	}

	type sbomImportAttempt struct {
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
	}

	return &gormigrate.Migration{
		ID: "20270710000100",
		Migrate: func(db *gorm.DB) error {
			// AutoMigrate also fills missing indexes if creation stopped after
			// the table was committed. No existing OTA table is touched.
			return db.AutoMigrate(
				&sbomRevision{}, &sbomComponent{}, &sbomHead{},
				&sbomFeedGeneration{}, &sbomAdvisoryPair{}, &sbomFeedHead{},
				&sbomImportAttempt{},
			)
		},
	}
}
