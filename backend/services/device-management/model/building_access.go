// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"math"
	"os"

	"github.com/devicechain-io/dc-microservice/geo"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

const EnvBuildingsPreview = "DC_BUILDINGS_PREVIEW"

// BuildingsPreviewEnabled reads the opt-in. A value it does not know refuses to start.
func BuildingsPreviewEnabled(getenv func(string) string) (bool, error) {
	return fleetPreviewEnabled(getenv, EnvBuildingsPreview)
}

// BuildingV2WritesEnabled gates authoring separately from reading stored plans.
func BuildingV2WritesEnabled(getenv func(string) string) (bool, error) {
	writes, err := fleetPreviewEnabled(getenv, "DC_BUILDINGS_V2_WRITES")
	if err != nil || !writes {
		return false, err
	}
	return BuildingsPreviewEnabled(getenv)
}

// BuildingV2Writes reports whether this pod accepts plans with several floors.
func BuildingV2Writes() bool {
	on, _ := BuildingV2WritesEnabled(os.Getenv)
	return on
}

// BuildingV3WritesEnabled requires the v2 writer rollout first.
func BuildingV3WritesEnabled(getenv func(string) string) (bool, error) {
	writes, err := fleetPreviewEnabled(getenv, "DC_BUILDINGS_V3_WRITES")
	if err != nil || !writes {
		return false, err
	}
	return BuildingV2WritesEnabled(getenv)
}

// BuildingV3Writes reports whether this pod accepts equipment and pipes.
func BuildingV3Writes() bool {
	on, _ := BuildingV3WritesEnabled(os.Getenv)
	return on
}

// BuildingsPreview gates reads throughout a rollout. Writes also require
// ConfirmBuildingWrite to check the live writers.
func BuildingsPreview() bool {
	on, _ := BuildingsPreviewEnabled(os.Getenv)
	return on
}

func BuildingRoomFencesEnabled(getenv func(string) string) (bool, error) {
	on, err := fleetPreviewEnabled(getenv, "DC_BUILDINGS_ROOM_FENCES")
	if err != nil || !on {
		return false, err
	}
	return BuildingsPreviewEnabled(getenv)
}

func (api *Api) RoomFencesPreview() bool {
	on, _ := BuildingRoomFencesEnabled(os.Getenv)
	return on && api.Zones3D
}

// ConfirmBuildingWrite requires both a settled lease and a fresh inventory.
func (api *Api) ConfirmBuildingWrite(ctx context.Context) bool {
	return api.buildingCensus.confirm(ctx)
}

func (Building) DefaultOrder() string { return "buildings.created_at DESC, buildings.token ASC" }

func (api *Api) Buildings(ctx context.Context, page rdb.Pagination) ([]Building, rdb.SearchResultsPagination, error) {
	var rows []Building
	if err := refuseScopedWrite(ctx); err != nil {
		return nil, rdb.SearchResultsPagination{}, err
	}
	pag, err := api.RDB.FindPage(ctx, &Building{}, func(db *gorm.DB) *gorm.DB {
		return db.Omit("draft")
	}, page, &rows)
	return rows, pag, err
}

func (api *Api) BuildingsByToken(ctx context.Context, tokens []string) ([]Building, error) {
	if err := refuseScopedWrite(ctx); err != nil {
		return nil, err
	}
	var rows []Building
	err := rdb.FindByKeys(api.RDB.DB(ctx).Omit("draft"), &rows, "token", tokens)
	return rows, err
}

func (live *PublishedBuildingPlan) Floor() (*planFloor, error) {
	_, ground, err := live.Floors()
	return ground, err
}

// Floors returns the published floors in document order and the ground floor
// from the same validated document.
func (live *PublishedBuildingPlan) Floors() ([]planFloor, *planFloor, error) {
	plan, _, err := readBuildingDocument(live.Version.Document, true)
	if err != nil {
		return nil, nil, err
	}
	return plan.Floors, plan.ground(), nil
}

// Validated plans have exactly one floor at order zero, in any array slot.
func (plan *buildingPlan) ground() *planFloor {
	for i := range plan.Floors {
		if plan.Floors[i].Order == 0 {
			return &plan.Floors[i]
		}
	}
	return nil
}

// Resolve identifiers in this tenant. editPlacement rechecks both rows
// under lock, including the version that selected the room and floor.
func (api *Api) BuildingPlacement(ctx context.Context, token string, edit PlacementEdit, key string, point *geo.Local) (int64, error) {
	b, err := api.buildingByToken(ctx, token, false)
	if err != nil {
		return 0, err
	}
	edit.Target.BuildingId = b.ID
	if edit.DeviceId, err = api.deviceIdByToken(ctx, edit.DeviceToken); err != nil {
		return 0, err
	}
	if point == nil {
		return api.UnplaceDevice(ctx, edit)
	}
	// Bound before narrowing to int32. The model checks the rounded point against the room.
	if !(math.Hypot(point.X, point.Y) <= geo.MaxBoxDistanceM && point.Z >= 0 && point.Z <= geo.MaxBoxSideM) {
		return 0, &InvalidArgumentError{Msg: "invalid local point"}
	}
	if b.PublishedVersion == nil || *b.PublishedVersion != edit.Target.Version {
		return 0, ErrBuildingConflict
	}
	var room BuildingSpace
	if err := api.RDB.DB(ctx).Select("floor_key").Where("building_id = ? AND version = ? AND space_key = ?", b.ID, edit.Target.Version, key).First(&room).Error; err != nil {
		return 0, err
	}
	xy := planPoint{point.X, point.Y}.mm()
	return api.PlaceDevice(ctx, edit, PlacementPoint{FloorKey: room.FloorKey, SpaceKey: key,
		XMm: int32(xy.x), YMm: int32(xy.y), ZMm: int32(math.Round(point.Z * 1000))})
}
