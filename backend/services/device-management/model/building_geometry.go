// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"cmp"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"

	"github.com/devicechain-io/dc-device-management/internal/roomindex"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/geo"
)

type mmPoint struct{ x, y int64 }

func (p planPoint) mm() mmPoint {
	xy := roomindex.Millimetres(p)
	return mmPoint{xy[0], xy[1]}
}

func (r buildingRoom) planarRing() (geo.PlanarRing, error) {
	corners := make([][2]float64, len(r.Polygon))
	for i, p := range r.Polygon {
		corners[i] = p
	}
	return geo.NewPlanarRing(corners)
}

func (r buildingRoom) contains(x, y float64) bool {
	// Plans round decimal ties before containment. Computed fixes use binary rounding.
	q := planPoint{roundToScale(x, 3), roundToScale(y, 3)}
	if !(math.Hypot(q[0], q[1]) <= geo.MaxBoxDistanceM) {
		return false
	}
	ring, err := r.planarRing()
	return err == nil && ring.Contains(q[0], q[1])
}

// Origin is the frame origin in picture pixels (right, down). The image's
// up axis points turnDegrees clockwise from local +y.
func (b PlanBackdrop) covers(p planPoint) bool {
	x, y := geo.Turn(p[0], p[1], b.TurnDegrees)
	scale := float64(b.MetresPerPixel)
	const tol = 0.001 // metres: rounding can move a corner on the image's edge past it
	return x >= -b.Origin[0]*scale-tol && x <= (float64(b.WidthPx)-b.Origin[0])*scale+tol &&
		y >= (b.Origin[1]-float64(b.HeightPx))*scale-tol && y <= b.Origin[1]*scale+tol
}

func (b PlanBackdrop) containsPoint(p planPoint) bool {
	return math.Hypot(p[0], p[1]) <= geo.MaxBoxDistanceM && b.covers(p)
}

// RoomRefusal names the room of the caller's own plan that cannot stay as it is, so that an
// editor can show it there. Its key passed ValidateToken, which bounds it.
type RoomRefusal struct{ Floor, Room, Reason string }

const (
	RoomCorners  = "CORNERS"
	RoomOutside  = "OUTSIDE"
	RoomCrosses  = "CROSSES"
	RoomOverlaps = "OVERLAPS"
	RoomArea     = "AREA" // the linked Area is gone, or its ID or token is another one now
)

func (e *RoomRefusal) Error() string {
	if e.Floor != "" {
		return fmt.Sprintf("floor %s room %s is refused: %s", e.Floor, e.Room, e.Reason)
	}
	return fmt.Sprintf("room %s is refused: %s", e.Room, e.Reason)
}

// Extensions gives the refusal its wire code and the room.
func (e *RoomRefusal) Extensions() map[string]any {
	ext := map[string]any{"code": CodeInvalidArgument, "room": e.Room, "reason": e.Reason}
	if e.Floor != "" {
		ext["floor"] = e.Floor
	}
	return ext
}

// Room identities and the budget span the document. Edges belong to this floor alone.
func validateRooms(rooms []buildingRoom, b PlanBackdrop, keys map[string]bool) error {
	const maxRooms = 2000
	if len(keys)+len(rooms) > maxRooms {
		if key := rooms[maxRooms-len(keys)].Key; core.ValidateToken(key) == nil {
			return &InvalidArgumentError{Msg: fmt.Sprintf("too many rooms starting with room %s, a building holds at most %d", key, maxRooms)}
		}
		return &InvalidArgumentError{Msg: fmt.Sprintf("too many rooms, a building holds at most %d", maxRooms)}
	}
	var edges []planEdge
	for i := range rooms {
		r := &rooms[i]
		if core.ValidateToken(r.Key) != nil {
			return fmt.Errorf("invalid room key at index %d", i)
		}
		if keys[r.Key] || !planLabel(&r.Name, 128) || r.Kind != "ROOM" ||
			(r.Area != nil && (!validPlanID(r.Area.ID) || core.ValidateToken(r.Area.Token) != nil)) {
			return fmt.Errorf("room %s is invalid or duplicated at index %d", r.Key, i)
		}
		keys[r.Key] = true
		n := len(r.Polygon)
		if n < 3 || n > 64 {
			return &RoomRefusal{Room: r.Key, Reason: RoomCorners}
		}
		for j, p := range r.Polygon {
			p = planPoint{roundToScale(p[0], 3), roundToScale(p[1], 3)}
			if !b.containsPoint(p) {
				return &RoomRefusal{Room: r.Key, Reason: RoomOutside}
			}
			r.Polygon[j] = p
		}
		ring, err := r.planarRing()
		if err != nil {
			return &RoomRefusal{Room: r.Key, Reason: RoomCrosses}
		}
		for a, end := range ring.EdgesMM {
			if a[1] != end[1] {
				enter := a[1] > end[1]
				if enter {
					a, end = end, a
				}
				edges = append(edges, planEdge{a, end, enter, i})
			}
		}
	}
	if len(rooms) < 2 {
		return nil
	}
	if disjointRooms(edges) == nil {
		return nil
	}
	// Edges are in room order and more rooms never undo an overlap, so the first
	// failing prefix ends in the later room of a pair, always the same one.
	later := sort.Search(len(rooms), func(i int) bool {
		end := sort.Search(len(edges), func(j int) bool { return edges[j].room > i })
		return disjointRooms(edges[:end]) != nil
	})
	return &RoomRefusal{Room: rooms[later].Key, Reason: RoomOverlaps}
}

// Between consecutive vertex heights each horizontal scan must alternate
// entering and leaving rooms. Horizontal walls have no interior height.
// Coincident walls sort exit before entry, so either winding shares a wall.
type planEdge struct {
	lo, hi [2]int64
	enter  bool
	room   int
}

// Compare at the start of the common y interval, then by slope. Any
// subsequent change of order is a proper crossing, checked on adjacency.
func wallOrder(a, b *planEdge) int {
	if a.lo[1] > b.lo[1] {
		return -wallOrder(b, a)
	}
	if s := geo.PlanarSide(a.lo, a.hi, b.lo); s != 0 {
		return cmp.Compare(s, 0)
	}
	if s := geo.PlanarSide(a.lo, a.hi, b.hi); s != 0 {
		return cmp.Compare(s, 0)
	}
	if a.enter != b.enter {
		if a.enter {
			return 1
		}
		return -1
	}
	return cmp.Compare(a.room, b.room)
}

// For E <= 128,000 edges, O(E log E) comparisons and O(E) space.
// The sorted slice moves O(E²) pointers in the worst case.
func disjointRooms(edges []planEdge) error {
	starts := make([]*planEdge, len(edges))
	for i := range edges {
		starts[i] = &edges[i]
	}
	ends := slices.Clone(starts)
	slices.SortFunc(starts, func(a, b *planEdge) int { return cmp.Compare(a.lo[1], b.lo[1]) })
	slices.SortFunc(ends, func(a, b *planEdge) int { return cmp.Compare(a.hi[1], b.hi[1]) })
	active := make([]*planEdge, 0, len(edges))
	cross := func(i int) bool {
		if i <= 0 || i >= len(active) {
			return false
		}
		a, b := active[i-1], active[i]
		return geo.PlanarSide(a.lo, a.hi, b.hi) > 0 && geo.PlanarSide(b.lo, b.hi, a.hi) < 0
	}
	overlap := errors.New("room interiors overlap")
	var changed []*planEdge
	for len(ends) > 0 {
		// Stop at every end too: a notch can close over another room there.
		y := ends[0].hi[1]
		if len(starts) > 0 {
			y = min(y, starts[0].lo[1])
		}
		changed = changed[:0]
		for len(ends) > 0 && ends[0].hi[1] <= y {
			i, found := slices.BinarySearchFunc(active, ends[0], wallOrder)
			if !found {
				return overlap
			}
			ends = ends[1:]
			active = slices.Delete(active, i, i+1)
			if cross(i) {
				return overlap
			}
			if i > 0 {
				changed = append(changed, active[i-1])
			}
		}
		for len(starts) > 0 && starts[0].lo[1] == y {
			e := starts[0]
			starts = starts[1:]
			i, _ := slices.BinarySearchFunc(active, e, wallOrder)
			active = slices.Insert(active, i, e)
			changed = append(changed, e)
			if cross(i) || cross(i+1) {
				return overlap
			}
		}
		// After all starts at this height, check both neighbours of every
		// added wall, and of the wall left of every removed one.
		for _, e := range changed {
			if e.hi[1] <= y {
				continue
			}
			i, _ := slices.BinarySearchFunc(active, e, wallOrder)
			if i > 0 && active[i-1].enter == e.enter || i+1 < len(active) && active[i+1].enter == e.enter {
				return overlap
			}
		}
	}
	return nil
}
