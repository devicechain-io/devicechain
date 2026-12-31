// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"strconv"

	"github.com/devicechain-io/dc-device-management/internal/roomindex"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

func replaceBuildingSpaces(tx *gorm.DB, v *BuildingVersion, floors []planFloor) error {
	if err := tx.Where("building_id = ?", v.BuildingId).Delete(&BuildingSpace{}).Error; err != nil {
		return err
	}
	var spaces []BuildingSpace
	for _, floor := range floors {
		for _, room := range floor.Rooms {
			space := BuildingSpace{BuildingId: v.BuildingId, Version: v.Version, FloorKey: floor.Key, SpaceKey: room.Key}
			origin, outline, err := roomindex.Local(room.Polygon)
			if err != nil {
				return err
			}
			space.FloorOrder = new(int64(floor.Order))
			space.OriginXMm, space.OriginYMm = &origin[0], &origin[1]
			space.OutlineMm = new(string(outline))
			if room.Area != nil {
				id, err := strconv.ParseUint(room.Area.ID, 10, 0)
				if err != nil {
					return err
				}
				space.AreaId = new(uint(id))
			}
			spaces = append(spaces, space)
		}
	}
	return rdb.CreateChunked(tx, &spaces).Error
}

func roomOwners(tx *gorm.DB, id uint) ([]roomFence, error) {
	rows := make([]roomFence, 0)
	err := tx.Where("building_id = ?", id).Order("fence_id").Find(&rows).Error
	return rows, err
}

type RoomOwner struct {
	BuildingToken, BuildingName, RoomKey, RoomName, FloorName string
}

// FenceRoomOwners reads each published document once, on the same snapshot
// as the bindings. Fence IDs exclude retired reservations and token reuse.
func (api *Api) FenceRoomOwners(ctx context.Context, ids []uint) (map[uint]*RoomOwner, error) {
	if err := refuseScopedWrite(ctx); err != nil {
		return nil, err
	}
	out := make(map[uint]*RoomOwner)
	err := api.RDB.ReadSnapshot(ctx, rdb.SnapshotOptions{}, func(_ context.Context, tx *gorm.DB) error {
		var bindings []roomFence
		if err := rdb.FindByKeys(tx, &bindings, "fence_id", ids); err != nil || len(bindings) == 0 {
			return err
		}
		byBuilding := make(map[uint]map[string]uint)
		var buildings []uint
		for _, binding := range bindings {
			if binding.BuildingId == nil || binding.FenceId == nil {
				return ErrBuildingConflict
			}
			id := *binding.BuildingId
			if byBuilding[id] == nil {
				buildings = append(buildings, id)
				byBuilding[id] = make(map[string]uint)
			}
			byBuilding[id][binding.SpaceKey] = *binding.FenceId
		}
		var plans []struct {
			BuildingId uint
			Token      string
			Name       string
			Document   []byte
		}
		q := tx.Model(&Building{}).Select("building_id, buildings.token, buildings.name, v.document").
			Joins("JOIN building_versions v ON v.tenant_id = buildings.tenant_id AND v.building_id = buildings.id AND v.version = buildings.published_version")
		if err := rdb.FindByKeys(q, &plans, "building_id", buildings); err != nil {
			return err
		}
		for _, row := range plans {
			plan, _, err := readBuildingDocument(row.Document, true)
			if err != nil {
				return err
			}
			for _, floor := range plan.Floors {
				for _, room := range floor.Rooms {
					if id, ok := byBuilding[row.BuildingId][room.Key]; ok {
						out[id] = &RoomOwner{row.Token, row.Name, room.Key, room.Name, floor.Name}
					}
				}
			}
		}
		if len(out) != len(bindings) {
			return ErrBuildingConflict
		}
		return nil
	})
	return out, err
}

type PublishedBuildingPlan struct {
	Building   *Building
	Version    BuildingVersion
	Rooms      []BuildingSpace
	RoomFences []roomFence
	Placements []Placement
	Devices    []*Device
	// Like the placements these keep their places for every caller. Whoever serves them withholds those.
	Equipment []planEquipment
	Pipes     []planPipe
}

func (api *Api) PublishedBuilding(ctx context.Context, token string) (*PublishedBuildingPlan, error) {
	if err := refuseScopedWrite(ctx); err != nil {
		return nil, err
	}
	var live PublishedBuildingPlan
	err := api.RDB.ReadSnapshot(ctx, rdb.SnapshotOptions{}, func(_ context.Context, tx *gorm.DB) error {
		var b Building
		if err := tx.Omit("draft").Where("token = ?", token).First(&b).Error; err != nil {
			return err
		}
		if b.PublishedVersion == nil {
			return gorm.ErrRecordNotFound
		}
		live.Building = &b
		if BuildingsPreview() && auth.Authorize(ctx, auth.DeviceRead) == nil {
			owners, err := roomOwners(tx, b.ID)
			if err != nil {
				return err
			}
			if len(owners) != 0 || api.RoomFencesPreview() {
				live.RoomFences = owners
			}
		}
		if err := buildingVersion(tx, b.ID, *b.PublishedVersion, &live.Version); err != nil {
			return err
		}
		plan, _, err := readBuildingDocument(live.Version.Document, true)
		if err != nil {
			return err
		}
		live.Version.Document, err = plan.unbindMissing(tx, live.Version.Document, readPublished)
		if err != nil {
			return err
		}
		// unbindMissing has cleared stale device references on this snapshot.
		live.Equipment, live.Pipes = plan.Equipment, plan.Pipes
		// The document is the raw plan: without the right to its places it keeps the rooms alone.
		if plan.checkPositions(ctx) != nil {
			plan.Equipment, plan.Pipes = []planEquipment{}, nil
			if live.Version.Document, err = json.Marshal(plan); err != nil {
				return err
			}
		}
		if err := tx.Select("id", "created_at", "tenant_id", "building_id", "version", "floor_key", "space_key", "area_id").
			Where("building_id = ? AND version = ?", b.ID, live.Version.Version).
			Order("space_key").Find(&live.Rooms).Error; err != nil {
			return err
		}
		current := tx.Model(&Device{}).Select("1").Where("devices.tenant_id = placements.tenant_id AND devices.id = placements.device_id AND devices.token = placements.device_token")
		if err := tx.Where("building_id = ? AND EXISTS (?)", b.ID, current).Order("device_id").Find(&live.Placements).Error; err != nil {
			return err
		}
		ids := make([]uint, 0, len(live.Placements))
		for _, p := range live.Placements {
			ids = append(ids, p.DeviceId)
		}
		live.Devices, err = rdb.LoadByKeyBatches(ids, func(batch []uint) ([]*Device, error) {
			return rdb.FindByIds[Device](tx.Select("id", "token", "name"), batch)
		})
		return err
	})
	if err != nil {
		return nil, err
	}
	return &live, nil
}
