// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/geo"
	"github.com/devicechain-io/dc-microservice/limit"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

const (
	// MaxBuildingDevices bounds one read of moving devices.
	MaxBuildingDevices = 100
	// buildingFixMaxAge is the age past which a fix no longer says where a device is.
	buildingFixMaxAge = 5 * time.Minute
)

// ErrReportedPositionsUnavailable is the one answer for a missing or failing position source.
var ErrReportedPositionsUnavailable = errors.New("reported positions are unavailable")

// ReportedPosition is a device's latest fix as its owner, device-state, stores it.
type ReportedPosition struct {
	Latitude, Longitude, Elevation, Accuracy *float64
	// VerticalAccuracy is the stated error of Elevation in metres. Without it the matcher
	// names no floor.
	VerticalAccuracy *float64
	OccurredAt       time.Time
}

// ReportedPositionReader reads latest fixes under the credentials of the caller in ctx.
// A device that is absent has no fix the caller may read.
type ReportedPositionReader interface {
	ReportedPositions(ctx context.Context, tokens []string) (map[string]ReportedPosition, error)
}

// BuildingDeviceStatus says whether a device's latest fix was placed, or why not.
type BuildingDeviceStatus string

const (
	BuildingDevicePlaced  BuildingDeviceStatus = "PLACED"
	BuildingDeviceStale   BuildingDeviceStatus = "STALE"
	BuildingDeviceNoFix   BuildingDeviceStatus = "NO_FIX"
	BuildingDeviceInvalid BuildingDeviceStatus = "INVALID_FIX"
	// BuildingDeviceUnknown is all that a limited member learns about a fix that is
	// not in a room they see, whatever the cause.
	BuildingDeviceUnknown      BuildingDeviceStatus = "UNKNOWN"
	BuildingDeviceFloorUnknown BuildingDeviceStatus = "FLOOR_UNKNOWN"
	BuildingDeviceRoomUnknown  BuildingDeviceStatus = "ROOM_UNKNOWN"
	BuildingDeviceOutside      BuildingDeviceStatus = "OUTSIDE"
)

// BuildingDevice is one requested device. Floor, Room and Point are set only when PLACED.
type BuildingDevice struct {
	Token    string
	Version  string // As in BuildingView: the plan it was looked up in.
	Status   BuildingDeviceStatus
	Floor    int        // Numbered as in BuildingView.
	Room     string     // Room key.
	Point    *geo.Local // In the frame of the room's outline, Z above its floor.
	Accuracy *float64
	FixedAt  *time.Time
}

// BuildingDevices places the latest fix of each requested device the caller can see now.
// A token the caller cannot see is left out, like one that does not exist.
//
// The fixes are read first and always, so neither the call nor its failure depends on
// what the caller may see. Access is decided afterwards, in one snapshot.
func (api *Api) BuildingDevices(ctx context.Context, building string, tokens []string) ([]BuildingDevice, error) {
	if _, ok := core.TenantFromContext(ctx); !ok || core.IsSystemContext(ctx) {
		return nil, core.ErrNoTenant
	}
	if len(tokens) > MaxBuildingDevices {
		return nil, limit.Exceeded("building devices", len(tokens), MaxBuildingDevices)
	}
	if api.ReportedPositions == nil {
		return nil, ErrReportedPositionsUnavailable
	}
	fixes, err := api.ReportedPositions.ReportedPositions(ctx, tokens)
	if err != nil {
		return nil, err
	}
	at := time.Now()

	type shownRoom struct {
		number int
		x, y   int64
	}
	shown := map[roomKey]shownRoom{}
	var version string
	var plan *buildingPlan
	var devices []Device
	err = api.RDB.ReadSnapshot(ctx, rdb.SnapshotOptions{}, func(_ context.Context, tx *gorm.DB) error {
		if len(tokens) == 0 {
			// Check access without loading a document for an empty request.
			var space struct{ SpaceKey string }
			return visibleBuildingSpaces(tx, building).Select("building_spaces.space_key").Take(&space).Error
		}
		rooms, published, err := visibleRooms(tx, building, true)
		if err != nil {
			return err
		}
		plan = published
		outlines := make([]ShownRoomOutline, len(rooms))
		for i, r := range rooms {
			outlines[i] = r.ShownRoomOutline
			shown[roomKey{r.FloorKey, r.SpaceKey}] = shownRoom{r.Floor, r.OriginXMm, r.OriginYMm}
		}
		if version, err = roomsVersion(tx.Statement.Context, rooms[0].Version, outlines); err != nil {
			return err
		}
		return rdb.FindByKeys(tx.Select("devices.id", "devices.token").Order("devices.token"), &devices, "token", tokens)
	})
	if err != nil {
		return nil, err
	}
	if plan == nil {
		return nil, nil
	}
	matcher := plan.prepareMatcher()
	_, limited := auth.ScopeFromContext(ctx)
	matcher.openEdges = limited

	out := make([]BuildingDevice, len(devices))
	for i, d := range devices {
		row := &out[i]
		row.Token, row.Version, row.Status = d.Token, version, BuildingDeviceNoFix
		fix, ok := fixes[d.Token]
		if !ok || fix.Latitude == nil || fix.Longitude == nil {
			continue
		}
		row.Accuracy, row.FixedAt = fix.Accuracy, &fix.OccurredAt
		m := matcher.match(fix.buildingFix(), at, buildingFixMaxAge)
		if room, ok := shown[roomKey{m.Floor, m.Room}]; ok && m.Reason == "" {
			row.Status, row.Floor, row.Room = BuildingDevicePlaced, room.number, m.Room
			row.Point = &geo.Local{X: m.Point.X - float64(room.x)/1000, Y: m.Point.Y - float64(room.y)/1000,
				Z: m.Point.Z - plan.floor(m.Floor).Z}
			continue
		}
		row.Status = unplacedStatus(m.Reason, limited)
	}
	return out, nil
}

// unplacedStatus explains a fix without a room to show. Stale and invalid are decided
// before the plan is looked at. Every other cause depends on rooms, so a limited
// member gets one answer for all of them.
func unplacedStatus(reason string, limited bool) BuildingDeviceStatus {
	switch {
	case reason == staleFix:
		return BuildingDeviceStale
	case reason == invalidFix:
		return BuildingDeviceInvalid
	case limited:
		return BuildingDeviceUnknown
	case reason == floorUnknown:
		return BuildingDeviceFloorUnknown
	case reason == roomUnknown:
		return BuildingDeviceRoomUnknown
	case reason == outsideRooms:
		return BuildingDeviceOutside
	}
	return BuildingDeviceUnknown // A room an older release published without an outline.
}

func (p ReportedPosition) buildingFix() buildingFix {
	f := buildingFix{Accuracy: p.Accuracy, Vertical: p.VerticalAccuracy}
	f.Lat, f.Lon, f.At = *p.Latitude, *p.Longitude, p.OccurredAt
	if p.Elevation != nil {
		f.Elevation, f.HasElevation = *p.Elevation, true
	}
	return f
}
