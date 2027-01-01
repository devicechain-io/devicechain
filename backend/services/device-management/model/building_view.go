// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/devicechain-io/dc-device-management/internal/roomindex"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

type BuildingView struct {
	Token string
	Name  string
	// Version identifies the rooms this caller sees. See roomsVersion.
	Version string
	Rooms   []BuildingViewRoom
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

// roomsVersion identifies the plan that an answer is about. Tenant-wide readers get the
// published version. A limited member gets a digest of what the view shows them anyway,
// so that a publication around their rooms stays unnoticed.
func roomsVersion(ctx context.Context, published int32, shown any) (string, error) {
	if _, limited := auth.ScopeFromContext(ctx); !limited {
		return fmt.Sprint(published), nil
	}
	doc, err := json.Marshal(shown)
	return fmt.Sprintf("%x", sha256.Sum256(doc)), err
}

// ShownRoomOutline is one room of that digest, in the order of the view.
type ShownRoomOutline struct {
	Floor    int
	SpaceKey string
	Outline  string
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
		Where("b.token = ?", token)
}

type roomKey struct{ floor, space string }

type visibleRoom struct {
	Name     string
	Version  int32
	FloorKey string
	Area     string
	ShownRoomOutline
	FloorOrder int64
	OriginXMm  int64
	OriginYMm  int64
}

// Query membership first, even for an old publication with no outlines.
// Only the matcher and a missing index need the document. Reach it through
// the same visible rows in the caller's snapshot.
func visibleRooms(tx *gorm.DB, token string, match bool) ([]visibleRoom, *buildingPlan, error) {
	var rooms []visibleRoom
	err := visibleBuildingSpaces(tx, token).Select(`b.name, building_spaces.version, building_spaces.floor_key, building_spaces.space_key,
		building_spaces.floor_order, building_spaces.origin_x_mm, building_spaces.origin_y_mm,
		COALESCE(areas.token, '') AS area, building_spaces.outline_mm AS outline`).Find(&rooms).Error
	if err != nil {
		return nil, nil, err
	}
	if len(rooms) == 0 {
		return nil, nil, gorm.ErrRecordNotFound
	}
	missing := slices.ContainsFunc(rooms, func(r visibleRoom) bool { return r.Outline == "" })
	var plan *buildingPlan
	if match || missing {
		var row struct{ Document []byte }
		if err := visibleBuildingSpaces(tx, token).
			Joins(`JOIN building_versions v ON v.tenant_id = b.tenant_id AND v.building_id = b.id AND v.version = b.published_version`).
			Select("v.document").Take(&row).Error; err != nil {
			return nil, nil, err
		}
		plan, _, err = readBuildingDocument(row.Document, true)
		if err != nil {
			// Validation errors can name hidden rooms.
			return nil, nil, errors.New("invalid published plan")
		}
	}
	if missing {
		if err := completeVisibleRooms(rooms, plan, tx.Dialector.Name() == "postgres"); err != nil {
			return nil, nil, err
		}
	}

	// Rank only the floors that survived scope, after filling any missing orders.
	slices.SortFunc(rooms, func(a, b visibleRoom) int {
		if a.FloorOrder != b.FloorOrder {
			return cmp.Compare(a.FloorOrder, b.FloorOrder)
		}
		return cmp.Compare(a.SpaceKey, b.SpaceKey)
	})
	floor := 0
	for i := range rooms {
		if i == 0 || rooms[i].FloorOrder != rooms[i-1].FloorOrder {
			floor++
		}
		rooms[i].Floor = floor
	}
	return rooms, plan, nil
}

// A pre-index publisher still pins the floor, room and Area. Use the immutable
// plan only for geometry, never for membership or the identity of an Area.
func completeVisibleRooms(rooms []visibleRoom, plan *buildingPlan, postgres bool) error {
	missing := make(map[roomKey]*visibleRoom)
	for i := range rooms {
		r := &rooms[i]
		if r.Outline == "" {
			missing[roomKey{r.FloorKey, r.SpaceKey}] = r
		}
	}
	for _, floor := range plan.Floors {
		for _, room := range floor.Rooms {
			key := roomKey{floor.Key, room.Key}
			r := missing[key]
			if r == nil {
				continue
			}
			origin, outline, err := roomindex.Local(room.Polygon)
			if err != nil {
				return err
			}
			r.FloorOrder = int64(floor.Order)
			r.OriginXMm, r.OriginYMm = origin[0], origin[1]
			r.Outline = string(outline)
			if postgres {
				// Match jsonb's rendering of integer pairs for the scoped version digest.
				r.Outline = strings.ReplaceAll(r.Outline, ",", ", ")
			}
			delete(missing, key)
		}
	}
	if len(missing) != 0 {
		return errors.New("visible room missing from published plan")
	}
	return nil
}

// BuildingView projects authorized rooms and independently authorized devices.
// The room set and pins share a snapshot, and only visible rooms receive pins.
func (api *Api) BuildingView(ctx context.Context, token string) (*BuildingView, error) {
	if _, ok := core.TenantFromContext(ctx); !ok || core.IsSystemContext(ctx) {
		return nil, core.ErrNoTenant
	}
	var view BuildingView
	err := api.RDB.ReadSnapshot(ctx, rdb.SnapshotOptions{}, func(_ context.Context, tx *gorm.DB) error {
		rooms, _, err := visibleRooms(tx, token, false)
		if err != nil {
			return err
		}
		view.Token, view.Name = token, rooms[0].Name
		view.Rooms = make([]BuildingViewRoom, len(rooms))
		type shown struct {
			room *BuildingViewRoom
			x, y int64
		}
		outlines := make([]ShownRoomOutline, len(rooms))
		byKey := make(map[roomKey]shown, len(rooms))
		for i, row := range rooms {
			room := &view.Rooms[i]
			outlines[i] = row.ShownRoomOutline
			room.Floor, room.Key, room.AreaToken = row.Floor, row.SpaceKey, row.Area
			if err := json.Unmarshal([]byte(row.Outline), &room.OutlineMm); err != nil {
				return err
			}
			byKey[roomKey{row.FloorKey, row.SpaceKey}] = shown{room, row.OriginXMm, row.OriginYMm}
		}

		if view.Version, err = roomsVersion(tx.Statement.Context, rooms[0].Version, outlines); err != nil {
			return err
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
