// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

type BuildingView struct {
	Token string
	Name  string
	Rooms []BuildingViewRoom
}

type BuildingViewRoom struct {
	Floor     int // One-based among visible floors.
	Key       string
	AreaToken string // Empty for an unlinked room (tenant-wide only).
	OutlineMm [][2]int64
	Devices   []BuildingViewDevice
}

type BuildingViewDevice struct {
	Token string
	XMm   int64
	YMm   int64
	ZMm   int64
}

// Keep the restricted models closed. For a scoped read, start at Area so
// ReachedFromDevice filters the pinned row before any geometry is returned.
// A tenant-wide reader also gets rooms without a live Area.
func visibleBuildingSpaces(tx *gorm.DB, token string) *gorm.DB {
	var q *gorm.DB
	if _, scoped := auth.ScopeFromContext(tx.Statement.Context); scoped {
		q = tx.Model(&Area{}).Joins("JOIN building_spaces ON areas.tenant_id = building_spaces.tenant_id AND areas.id = building_spaces.area_id")
	} else {
		q = tx.Model(&BuildingSpace{}).Joins("LEFT JOIN areas ON areas.tenant_id = building_spaces.tenant_id AND areas.id = building_spaces.area_id AND areas.deleted_at IS NULL")
	}
	return q.Joins(`JOIN buildings b ON b.tenant_id = building_spaces.tenant_id AND b.id = building_spaces.building_id
		AND b.published_version = building_spaces.version`).
		Where("b.token = ? AND building_spaces.outline_mm IS NOT NULL", token)
}

// BuildingView projects only indexed geometry and live, independently
// authorized devices. Both statements read one snapshot, and a pin is returned
// only in a room the first statement showed this caller.
func (api *Api) BuildingView(ctx context.Context, token string) (*BuildingView, error) {
	if _, ok := core.TenantFromContext(ctx); !ok || core.IsSystemContext(ctx) {
		return nil, core.ErrNoTenant
	}
	var view BuildingView
	err := api.RDB.ReadSnapshot(ctx, rdb.SnapshotOptions{}, func(_ context.Context, tx *gorm.DB) error {
		var rooms []struct {
			Name      string
			Floor     int
			FloorKey  string
			SpaceKey  string
			Area      string
			Outline   string
			OriginXMm int64
			OriginYMm int64
		}
		err := visibleBuildingSpaces(tx, token).Select(`b.name, building_spaces.floor_key, building_spaces.space_key,
			building_spaces.origin_x_mm, building_spaces.origin_y_mm,
			COALESCE(areas.token, '') AS area, building_spaces.outline_mm AS outline,
			DENSE_RANK() OVER (ORDER BY building_spaces.floor_order) AS floor`).
			Order("floor, building_spaces.space_key").Find(&rooms).Error
		if err != nil {
			return err
		}
		if len(rooms) == 0 {
			return gorm.ErrRecordNotFound
		}
		view.Token, view.Name = token, rooms[0].Name
		view.Rooms = make([]BuildingViewRoom, len(rooms))
		type roomKey struct{ floor, space string }
		type shown struct {
			room *BuildingViewRoom
			x, y int64
		}
		byKey := make(map[roomKey]shown, len(rooms))
		for i, row := range rooms {
			room := &view.Rooms[i]
			room.Floor, room.Key, room.AreaToken = row.Floor, row.SpaceKey, row.Area
			if err := json.Unmarshal([]byte(row.Outline), &room.OutlineMm); err != nil {
				return err
			}
			byKey[roomKey{row.FloorKey, row.SpaceKey}] = shown{room, row.OriginXMm, row.OriginYMm}
		}

		// Do not join the room set here: PostgreSQL ran that subquery once per
		// pin, past the snapshot timeout for a limited caller of a large plan.
		var pins []struct {
			FloorKey string
			SpaceKey string
			BuildingViewDevice
		}
		err = tx.Model(&Device{}).
			Joins(`JOIN placements p ON p.tenant_id = devices.tenant_id AND p.device_id = devices.id AND p.device_token = devices.token`).
			Joins(`JOIN buildings b ON b.tenant_id = p.tenant_id AND b.id = p.building_id AND b.token = ?`, token).
			Where("p.space_key IS NOT NULL").
			Select(`p.floor_key, p.space_key, devices.token, p.x_mm, p.y_mm, p.z_mm`).
			Order("devices.token").Find(&pins).Error
		if err != nil {
			return err
		}
		for _, pin := range pins {
			at, ok := byKey[roomKey{pin.FloorKey, pin.SpaceKey}]
			if !ok {
				continue // A room this caller does not see.
			}
			pin.XMm, pin.YMm = pin.XMm-at.x, pin.YMm-at.y
			at.room.Devices = append(at.room.Devices, pin.BuildingViewDevice)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &view, nil
}
