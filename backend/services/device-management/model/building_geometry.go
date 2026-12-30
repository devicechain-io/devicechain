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

// Integer millimetres make all orientation and area tests exact. Even 64
// cross products of differences up to 20,000,000 fit comfortably in int64.
type mmPoint struct{ x, y int64 }

func (p planPoint) mm() mmPoint {
	xy := roomindex.Millimetres(p)
	return mmPoint{xy[0], xy[1]}
}

func side(a, b, p mmPoint) int64 {
	return (b.x-a.x)*(p.y-a.y) - (b.y-a.y)*(p.x-a.x)
}

func between(a, b, p mmPoint) bool {
	return min(a.x, b.x) <= p.x && p.x <= max(a.x, b.x) && min(a.y, b.y) <= p.y && p.y <= max(a.y, b.y)
}

// contains includes the wall of the selected room. Count a ray through a
// vertex just once by taking the lower end of each edge and omitting the top.
func (r buildingRoom) contains(x, y float64) bool {
	q := planPoint{roundToScale(x, 3), roundToScale(y, 3)}
	if !(math.Hypot(q[0], q[1]) <= geo.MaxBoxDistanceM) || len(r.Polygon) < 3 {
		return false
	}
	p := q.mm()
	inside := false
	a := r.Polygon[len(r.Polygon)-1].mm()
	for _, v := range r.Polygon {
		b := v.mm()
		s := side(a, b, p)
		if s == 0 && between(a, b, p) {
			return true
		}
		if (a.y > p.y) != (b.y > p.y) && (s > 0) == (b.y > a.y) {
			inside = !inside
		}
		a = b
	}
	return inside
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
		ring := make([]mmPoint, n)
		for j, p := range r.Polygon {
			p = planPoint{roundToScale(p[0], 3), roundToScale(p[1], 3)}
			if !b.containsPoint(p) {
				return &RoomRefusal{Room: r.Key, Reason: RoomOutside}
			}
			r.Polygon[j], ring[j] = p, p.mm()
		}
		var area int64
		for j, a := range ring {
			next := (j + 1) % n
			end := ring[next]
			area += side(mmPoint{}, a, end)
			for k, c := range ring[:j] {
				d := ring[k+1]
				if a == c || (k+1 != j && next != k && intersects(a, end, c, d)) {
					return &RoomRefusal{Room: r.Key, Reason: RoomCrosses}
				}
			}
			prev := ring[(j+n-1)%n]
			if side(prev, a, end) == 0 && !between(prev, end, a) {
				return &RoomRefusal{Room: r.Key, Reason: RoomCrosses}
			}
		}
		if area == 0 {
			return &RoomRefusal{Room: r.Key, Reason: RoomCrosses}
		}
		for j, a := range ring {
			end := ring[(j+1)%n]
			if a.y != end.y {
				enter := (a.y > end.y) == (area > 0)
				if a.y > end.y {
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

func intersects(a, b, c, d mmPoint) bool {
	u, v, w, z := side(a, b, c), side(a, b, d), side(c, d, a), side(c, d, b)
	return u == 0 && between(a, b, c) || v == 0 && between(a, b, d) ||
		w == 0 && between(c, d, a) || z == 0 && between(c, d, b) ||
		cmp.Compare(u, 0)*cmp.Compare(v, 0) < 0 && cmp.Compare(w, 0)*cmp.Compare(z, 0) < 0
}

// Between consecutive vertex heights each horizontal scan must alternate
// entering and leaving rooms. Horizontal walls have no interior height.
// Coincident walls sort exit before entry, so either winding shares a wall.
type planEdge struct {
	lo, hi mmPoint
	enter  bool
	room   int
}

// Compare at the start of the common y interval, then by slope. Any
// subsequent change of order is a proper crossing, checked on adjacency.
func wallOrder(a, b *planEdge) int {
	if a.lo.y > b.lo.y {
		return -wallOrder(b, a)
	}
	if s := side(a.lo, a.hi, b.lo); s != 0 {
		return cmp.Compare(s, 0)
	}
	if s := side(a.lo, a.hi, b.hi); s != 0 {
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
	slices.SortFunc(starts, func(a, b *planEdge) int { return cmp.Compare(a.lo.y, b.lo.y) })
	slices.SortFunc(ends, func(a, b *planEdge) int { return cmp.Compare(a.hi.y, b.hi.y) })
	active := make([]*planEdge, 0, len(edges))
	cross := func(i int) bool {
		if i <= 0 || i >= len(active) {
			return false
		}
		a, b := active[i-1], active[i]
		return side(a.lo, a.hi, b.hi) > 0 && side(b.lo, b.hi, a.hi) < 0
	}
	overlap := errors.New("room interiors overlap")
	var changed []*planEdge
	for len(ends) > 0 {
		// Stop at every end too: a notch can close over another room there.
		y := ends[0].hi.y
		if len(starts) > 0 {
			y = min(y, starts[0].lo.y)
		}
		changed = changed[:0]
		for len(ends) > 0 && ends[0].hi.y <= y {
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
		for len(starts) > 0 && starts[0].lo.y == y {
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
			if e.hi.y <= y {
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
