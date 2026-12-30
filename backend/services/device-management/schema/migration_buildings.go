// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package schema

import (
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"gorm.io/datatypes"
	"gorm.io/gorm"
)

var _ = MigrationChain.Register(NewBuildingsSchema())

// Frozen snapshots. Keep every tenant column explicit for catalog-driven purge
// by earlier pods. Frame, area and device IDs point outside the building graph
// and must not block those pods' deletes.
type building struct {
	ID               uint           `gorm:"primaryKey"`
	CreatedAt        time.Time      `gorm:"not null"`
	TenantId         string         `gorm:"not null;size:128"`
	UpdatedAt        time.Time      `gorm:"not null"`
	Token            string         `gorm:"not null;size:128"`
	Name             string         `gorm:"not null;size:128"`
	FrameId          uint           `gorm:"not null"`
	Draft            datatypes.JSON `gorm:"not null"`
	PublishedVersion *int32         `gorm:"check:ck_buildings_version,published_version > 0"`
	PlacementEpoch   int64          `gorm:"not null;default:0;check:ck_buildings_epoch,placement_epoch >= 0"`
}

type buildingVersion struct {
	ID          uint           `gorm:"primaryKey"`
	CreatedAt   time.Time      `gorm:"not null"`
	TenantId    string         `gorm:"not null;size:128"`
	BuildingId  uint           `gorm:"not null"`
	Version     int32          `gorm:"not null;check:ck_building_version,version > 0"`
	Document    datatypes.JSON `gorm:"not null"`
	PublishedBy string         `gorm:"not null;size:128"`
}

type buildingSpace struct {
	ID         uint      `gorm:"primaryKey"`
	CreatedAt  time.Time `gorm:"not null"`
	TenantId   string    `gorm:"not null;size:128"`
	BuildingId uint      `gorm:"not null"`
	Version    int32     `gorm:"not null"`
	FloorKey   string    `gorm:"not null;size:128"`
	SpaceKey   string    `gorm:"not null;size:128"`
	AreaId     *uint
}

type placement struct {
	ID          uint      `gorm:"primaryKey"`
	CreatedAt   time.Time `gorm:"not null"`
	TenantId    string    `gorm:"not null;size:128"`
	UpdatedAt   time.Time `gorm:"not null"`
	BuildingId  uint      `gorm:"not null"`
	DeviceId    uint      `gorm:"not null"`
	DeviceToken string    `gorm:"not null;size:128"`
	FloorKey    string    `gorm:"not null;size:128"`
	SpaceKey    *string   `gorm:"size:128;check:ck_placement_point,(space_key IS NULL AND x_mm IS NULL AND y_mm IS NULL AND z_mm IS NULL) OR (space_key IS NOT NULL AND x_mm IS NOT NULL AND y_mm IS NOT NULL AND z_mm IS NOT NULL)"`
	XMm         *int32    `gorm:"column:x_mm"`
	YMm         *int32    `gorm:"column:y_mm"`
	ZMm         *int32    `gorm:"column:z_mm"`
	UpdatedBy   string    `gorm:"not null;size:128"`
	InferredAt  *time.Time
}

type buildingPicture struct {
	ID         uint      `gorm:"primaryKey"`
	CreatedAt  time.Time `gorm:"not null"`
	TenantId   string    `gorm:"not null;size:128"`
	BuildingId uint      `gorm:"not null"`
	Token      string    `gorm:"not null;size:128"`
	Status     string    `gorm:"not null;size:8;check:ck_picture_status,(status = 'PENDING' AND lease_until IS NOT NULL) OR (status = 'READY' AND object_ref IS NOT NULL AND object_ref <> '' AND lease_until IS NULL)"`
	SHA256     string    `gorm:"not null;column:sha256;type:char(64)"`
	SizeBytes  int32     `gorm:"not null;check:ck_picture_size,size_bytes BETWEEN 1 AND 20000000"`
	WidthPx    int32     `gorm:"not null;check:ck_picture_pixels,width_px > 0 AND height_px > 0 AND CAST(width_px AS bigint) * height_px <= 40000000"`
	HeightPx   int32     `gorm:"not null"`
	ObjectRef  *string   `gorm:"type:text"`
	CreatedBy  string    `gorm:"not null;size:128"`
	LeaseUntil *time.Time
}

// NewBuildingsSchema adds only new tables. A restart can find a table with
// any prefix of its indexes and constraints already installed.
func NewBuildingsSchema() *gormigrate.Migration {
	return &gormigrate.Migration{
		ID: "20270701000001",
		Migrate: func(tx *gorm.DB) error {
			for _, table := range []any{&building{}, &buildingVersion{}, &buildingSpace{}, &placement{}, &buildingPicture{}} {
				if !tx.Migrator().HasTable(table) {
					if err := tx.Migrator().CreateTable(table); err != nil {
						return err
					}
				}
			}
			for _, stmt := range []string{
				`CREATE UNIQUE INDEX IF NOT EXISTS uix_buildings_id ON buildings (tenant_id,id)`,
				`CREATE UNIQUE INDEX IF NOT EXISTS uix_buildings_token ON buildings (tenant_id,token)`,
				`CREATE INDEX IF NOT EXISTS ix_buildings_list ON buildings (tenant_id,created_at DESC,token)`,
				`CREATE INDEX IF NOT EXISTS ix_buildings_frame ON buildings (tenant_id,frame_id)`,
				`CREATE UNIQUE INDEX IF NOT EXISTS uix_building_versions_id ON building_versions (tenant_id,id)`,
				`CREATE UNIQUE INDEX IF NOT EXISTS uix_building_versions_version ON building_versions (tenant_id,building_id,version)`,
				`CREATE UNIQUE INDEX IF NOT EXISTS uix_building_spaces_id ON building_spaces (tenant_id,id)`,
				`CREATE UNIQUE INDEX IF NOT EXISTS uix_building_spaces_key ON building_spaces (tenant_id,building_id,floor_key,space_key)`,
				`CREATE INDEX IF NOT EXISTS ix_building_spaces_area ON building_spaces (tenant_id,area_id) WHERE area_id IS NOT NULL`,
				`CREATE UNIQUE INDEX IF NOT EXISTS uix_placements_id ON placements (tenant_id,id)`,
				`CREATE UNIQUE INDEX IF NOT EXISTS uix_placements_device ON placements (tenant_id,device_id)`,
				`CREATE INDEX IF NOT EXISTS ix_placements_space ON placements (tenant_id,building_id,floor_key,space_key,device_id)`,
				`CREATE UNIQUE INDEX IF NOT EXISTS uix_building_pictures_id ON building_pictures (tenant_id,id)`,
				`CREATE UNIQUE INDEX IF NOT EXISTS uix_building_pictures_token ON building_pictures (tenant_id,token)`,
				`CREATE UNIQUE INDEX IF NOT EXISTS uix_building_pictures_digest ON building_pictures (tenant_id,building_id,sha256)`,
				`CREATE INDEX IF NOT EXISTS ix_building_pictures_lease ON building_pictures (tenant_id,status,lease_until)`,
				`CREATE INDEX IF NOT EXISTS ix_building_pictures_status ON building_pictures (tenant_id,building_id,status)`,
			} {
				if err := tx.Exec(stmt).Error; err != nil {
					return err
				}
			}
			if tx.Dialector.Name() != "postgres" {
				return nil
			}
			// The same catalog lookup and replay validation cover CHECKs and
			// foreign keys. No back edge from the published pointer to history.
			const parent = `FOREIGN KEY (tenant_id,building_id) REFERENCES "device-management".buildings (tenant_id,id)`
			for _, c := range []struct{ table, name, clause string }{
				{"buildings", "ck_buildings_draft", `CHECK (jsonb_typeof(draft) = 'object')`},
				{"building_versions", "ck_building_document", `CHECK (jsonb_typeof(document) = 'object')`},
				{"building_pictures", "ck_picture_digest", `CHECK (sha256 ~ '^[0-9a-f]{64}$')`},
				{"building_versions", "fk_building_versions_building", parent},
				{"building_spaces", "fk_building_spaces_building", parent},
				{"building_spaces", "fk_building_spaces_version", `FOREIGN KEY (tenant_id,building_id,version)
					REFERENCES "device-management".building_versions (tenant_id,building_id,version)`},
				{"placements", "fk_placements_building", parent},
				{"building_pictures", "fk_building_pictures_building", parent},
			} {
				if err := addForeignKeyIfAbsent(tx, c.table, c.name,
					`ALTER TABLE "device-management".`+c.table+" ADD CONSTRAINT "+c.name+" "+c.clause); err != nil {
					return err
				}
			}
			return nil
		},
		Rollback: func(tx *gorm.DB) error {
			return dropTables(tx, []string{"building_pictures", "placements", "building_spaces", "building_versions", "buildings"})
		},
	}
}
