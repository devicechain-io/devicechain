// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"database/sql"
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewLocalFramesSchema())

// localFrame and localFrameRevision are snapshots of the two entities as of this migration, never
// the live models.
type localFrame struct {
	ID        uint `gorm:"primarykey"`
	CreatedAt time.Time
	UpdatedAt time.Time
	DeletedAt gorm.DeletedAt `gorm:"index"`

	TenantId    string         `gorm:"index;not null;size:128"`
	Token       string         `gorm:"index;not null;size:128"`
	Name        sql.NullString `gorm:"size:128"`
	Description sql.NullString `gorm:"size:1024"`

	Revision        int32   `gorm:"not null"`
	Latitude        float64 `gorm:"not null"`
	Longitude       float64 `gorm:"not null"`
	ElevationMeters float64 `gorm:"not null"`
	YawDegrees      float64 `gorm:"not null"`
}

type localFrameRevision struct {
	ID        uint `gorm:"primarykey"`
	CreatedAt time.Time

	TenantId     string `gorm:"index;not null;size:128"`
	LocalFrameId uint   `gorm:"not null"`

	Revision        int32   `gorm:"not null"`
	Latitude        float64 `gorm:"not null"`
	Longitude       float64 `gorm:"not null"`
	ElevationMeters float64 `gorm:"not null"`
	YawDegrees      float64 `gorm:"not null"`
}

// NewLocalFramesSchema creates the local coordinate frames and their immutable revisions. Both are
// new tables that no earlier pod reads. Every step is a no-op when it has already run.
func NewLocalFramesSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270601000041",
		Migrate: func(tx *gorm.DB) error {
			if err := tx.AutoMigrate(&localFrame{}, &localFrameRevision{}); err != nil {
				return err
			}
			if err := createTenantTokenIndex(tx, &localFrame{}); err != nil {
				return err
			}
			return tx.Exec(`CREATE UNIQUE INDEX IF NOT EXISTS "uix_local_frame_revisions_frame_revision" ` +
				`ON "device-management".local_frame_revisions (tenant_id, local_frame_id, revision)`).Error
		},
		Rollback: func(tx *gorm.DB) error {
			return dropTables(tx, []string{"local_frame_revisions", "local_frames"})
		},
	}
}
