// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/datatypes"
)

// Building holds the mutable draft and the pointer to the published plan.
type Building struct {
	rdb.TenantScoped

	ID               uint           `gorm:"primaryKey"`
	CreatedAt        time.Time      `gorm:"not null"`
	UpdatedAt        time.Time      `gorm:"not null"`
	Token            string         `gorm:"not null;size:128"`
	Name             string         `gorm:"not null;size:128"`
	FrameId          uint           `gorm:"not null"`
	Draft            datatypes.JSON `gorm:"not null"`
	PlacementEpoch   int64          `gorm:"not null;default:0"`
	PublishedVersion *int32
}

// BuildingVersion is an immutable publication. Placements stay current across versions.
type BuildingVersion struct {
	rdb.TenantScoped

	ID          uint           `gorm:"primaryKey"`
	CreatedAt   time.Time      `gorm:"not null"`
	BuildingId  uint           `gorm:"not null"`
	Version     int32          `gorm:"not null"`
	Document    datatypes.JSON `gorm:"not null"`
	PublishedBy string         `gorm:"not null;size:128"`
}

// BuildingSpace indexes rooms of the active version only.
type BuildingSpace struct {
	rdb.TenantScoped

	ID         uint      `gorm:"primaryKey"`
	CreatedAt  time.Time `gorm:"not null"`
	BuildingId uint      `gorm:"not null"`
	Version    int32     `gorm:"not null"`
	FloorKey   string    `gorm:"not null;size:128"`
	SpaceKey   string    `gorm:"not null;size:128"`
	AreaId     *uint

	// Write only. Legacy publishers leave these NULL during the rollout.
	FloorOrder *int64  `gorm:"->:false;<-:create" json:"-"`
	OriginXMm  *int64  `gorm:"->:false;<-:create" json:"-"`
	OriginYMm  *int64  `gorm:"->:false;<-:create" json:"-"`
	OutlineMm  *string `gorm:"type:jsonb;->:false;<-:create" json:"-"`
}

// Placement pins the device row ID. A nil space and nil coordinates mean it needs a place.
type Placement struct {
	rdb.TenantScoped

	ID          uint      `gorm:"primaryKey"`
	CreatedAt   time.Time `gorm:"not null"`
	UpdatedAt   time.Time `gorm:"not null"`
	BuildingId  uint      `gorm:"not null"`
	DeviceId    uint      `gorm:"not null"`
	DeviceToken string    `gorm:"not null;size:128"`
	FloorKey    string    `gorm:"not null;size:128"`
	SpaceKey    *string   `gorm:"size:128"`
	XMm         *int32    `gorm:"column:x_mm"`
	YMm         *int32    `gorm:"column:y_mm"`
	ZMm         *int32    `gorm:"column:z_mm"`
	UpdatedBy   string    `gorm:"not null;size:128"`
	InferredAt  *time.Time
}

type buildingPictureDeletion struct {
	rdb.TenantScoped

	PictureId  uint
	Token      string
	SHA256     string `gorm:"column:sha256"`
	ObjectRef  string
	SizeBytes  int32
	LeaseUntil *time.Time
}

// BuildingPicture owns the upload lease or the ready object referenced by plan history.
type BuildingPicture struct {
	rdb.TenantScoped

	ID         uint      `gorm:"primaryKey"`
	CreatedAt  time.Time `gorm:"not null"`
	BuildingId uint      `gorm:"not null"`
	Token      string    `gorm:"not null;size:128"`
	Status     string    `gorm:"not null;size:8"`
	SHA256     string    `gorm:"not null;column:sha256;type:char(64)"`
	SizeBytes  int32     `gorm:"not null"`
	WidthPx    int32     `gorm:"not null"`
	HeightPx   int32     `gorm:"not null"`
	ObjectRef  *string   `gorm:"type:text"`
	CreatedBy  string    `gorm:"not null;size:128"`
	LeaseUntil *time.Time
}
