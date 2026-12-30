// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"math"
	"math/bits"
	"time"

	"github.com/devicechain-io/dc-microservice/geo"
)

// Bounds are optional metres. Only a trusted indoor feed can supply Vertical.
type buildingFix struct {
	geo.Fix
	Accuracy, Vertical *float64
}

type buildingMatch struct {
	Point       geo.Local
	HasZ        bool
	Age         time.Duration
	Floor, Room string
	Reason      string
}

const (
	invalidFix   = "invalid"
	staleFix     = "stale"
	floorUnknown = "floor unknown"
	roomUnknown  = "room unknown"
	outsideRooms = "outside"
)

// Projecting a fix leaves less than this in millimetres. Without it a point exactly on a
// millimetre would be widened by a whole one.
const projectionNoiseMM = 0.001

type buildingMatcher struct {
	frame  geo.Frame
	floors []matchFloor
	// openEdges is for a caller who may not learn that a hidden floor adjoins: a height range
	// that touches a floor's edge is then on no floor, whether or not another floor starts
	// there. Walls need no such rule. Rooms never overlap, so a circle clear of a room's own
	// walls reaches no neighbour.
	openEdges bool
}

type matchFloor struct {
	key         string
	bottom, top int64
	rooms       []matchRoom
}

type matchRoom struct {
	key    string
	lo, hi mmPoint
	ring   []mmPoint
}

// Prepare once from readBuildingDocument(document, true), with its pinned frame.
// O(E) time and storage for E <= 2,000 * 64 edges. Each fix visits <= 60 floors,
// then only one floor's boxes and the edges of candidate rooms (O(E) worst case).
func (p *buildingPlan) prepareMatcher() *buildingMatcher {
	m := &buildingMatcher{frame: p.Frame.geoFrame()}
	for _, f := range p.Floors {
		z := int64(math.Round(f.Z * 1000))
		floor := matchFloor{key: f.Key, bottom: z, top: z + int64(math.Round(f.Height*1000))}
		for _, r := range f.Rooms {
			room := matchRoom{key: r.Key, ring: make([]mmPoint, len(r.Polygon))}
			room.lo = r.Polygon[0].mm()
			room.hi = room.lo
			for i, v := range r.Polygon {
				q := v.mm()
				room.ring[i] = q
				room.lo = mmPoint{min(room.lo.x, q.x), min(room.lo.y, q.y)}
				room.hi = mmPoint{max(room.hi.x, q.x), max(room.hi.y, q.y)}
			}
			floor.rooms = append(floor.rooms, room)
		}
		m.floors = append(m.floors, floor)
	}
	return m
}

// Point is in plan metres. Without elevation, project XY at the frame origin's
// elevation and leave Z absent. A stale point is for historical display only.
func (m *buildingMatcher) match(f buildingFix, at time.Time, maxAge time.Duration) buildingMatch {
	if f.Validate() != nil || math.IsNaN(f.Elevation) || math.IsInf(f.Elevation, 0) ||
		f.At.IsZero() || at.IsZero() || f.At.After(at) || maxAge < 0 {
		return buildingMatch{Reason: invalidFix}
	}
	for _, bound := range []*float64{f.Accuracy, f.Vertical} {
		if bound != nil && !(*bound >= 0 && *bound <= math.MaxFloat64) {
			return buildingMatch{Reason: invalidFix}
		}
	}
	if !f.HasElevation {
		f.Elevation = m.frame.OriginElevation
	}
	q := m.frame.ToLocal(f.Lat, f.Lon, f.Elevation)
	if !(math.Hypot(math.Hypot(q.X, q.Y), q.Z) <= math.MaxFloat64) {
		return buildingMatch{Reason: invalidFix}
	}
	if !f.HasElevation {
		q.Z = 0
	}
	out := buildingMatch{Point: q, HasZ: f.HasElevation, Age: at.Sub(f.At)}
	if _, _, fresh := geo.Effective(&f.Fix, maxAge, nil, at, geo.ModeEffective); !fresh {
		out.Reason = staleFix
		return out
	}
	out.Reason = floorUnknown
	if !f.HasElevation || f.Vertical == nil || *f.Vertical > geo.MaxBoxDistanceM ||
		math.Abs(q.Z) > geo.MaxBoxDistanceM+0.001 {
		return out
	}
	// Each end of the height range is rounded outwards on its own.
	low := int64(math.Floor((q.Z-*f.Vertical)*1000 + projectionNoiseMM))
	high := int64(math.Ceil((q.Z+*f.Vertical)*1000 - projectionNoiseMM))
	// Even a single point touching two closed slabs is ambiguous.
	var floor *matchFloor
	for i := range m.floors {
		level := &m.floors[i]
		if high < level.bottom || low > level.top {
			continue
		}
		if floor != nil || low < level.bottom || high > level.top ||
			m.openEdges && (low == level.bottom || high == level.top) {
			return out
		}
		floor = level
	}
	if floor != nil {
		out.Floor = floor.key
		out.Room, out.Reason = floor.locate(q, f.Accuracy)
	}
	return out
}

func (floor *matchFloor) locate(q geo.Local, accuracy *float64) (string, string) {
	if accuracy == nil {
		return "", roomUnknown
	}
	// Only points within the plan's reach can be inside. Bound conversions
	// before integer arithmetic and round uncertainty outwards.
	if math.Hypot(q.X, q.Y) > geo.MaxBoxDistanceM+0.001+*accuracy || len(floor.rooms) == 0 {
		return "", outsideRooms
	}
	if *accuracy >= geo.MaxBoxDistanceM {
		return "", roomUnknown
	}
	p := planPoint{q.X, q.Y}.mm()
	// Rounding moved the point; the circle has to cover where it was, too.
	moved := math.Hypot(q.X*1000-float64(p.x), q.Y*1000-float64(p.y))
	r := int64(math.Ceil(*accuracy*1000 + moved - projectionNoiseMM))
	key := ""
	for _, room := range floor.rooms {
		if p.x+r < room.lo.x || p.x-r > room.hi.x || p.y+r < room.lo.y || p.y-r > room.hi.y {
			continue
		}
		inside := false
		a := room.ring[len(room.ring)-1]
		for _, b := range room.ring {
			s := geo.PlanarSide([2]int64{a.x, a.y}, [2]int64{b.x, b.y}, [2]int64{p.x, p.y})
			if touchesWall(a, b, p, r, s) {
				return "", roomUnknown
			}
			// Same half-open ray as buildingRoom.contains, after excluding walls.
			if (a.y > p.y) != (b.y > p.y) && (s > 0) == (b.y > a.y) {
				inside = !inside
			}
			a = b
		}
		if inside {
			if key != "" {
				return "", roomUnknown
			}
			key = room.key
		}
	}
	if key == "" {
		return "", outsideRooms
	}
	return key, ""
}

// Clamp the nearest point to the segment. In its interior compare
// cross² <= radius² * length² exactly: each factor fits 64 bits, its
// square can require 100. Equality includes tangency, even at radius zero.
func touchesWall(a, b, p mmPoint, radius, cross int64) bool {
	dx, dy := b.x-a.x, b.y-a.y
	x, y := p.x-a.x, p.y-a.y
	dot, length2 := x*dx+y*dy, dx*dx+dy*dy
	if dot <= 0 {
		return x*x+y*y <= radius*radius
	}
	if dot >= length2 {
		x, y = p.x-b.x, p.y-b.y
		return x*x+y*y <= radius*radius
	}
	if cross < 0 {
		cross = -cross
	}
	leftHi, leftLo := bits.Mul64(uint64(cross), uint64(cross))
	rightHi, rightLo := bits.Mul64(uint64(radius*radius), uint64(length2))
	return leftHi < rightHi || leftHi == rightHi && leftLo <= rightLo
}
