// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package core

import (
	stdcmp "cmp"
	"time"
)

// Direction is the way a device goes through a gate: forward along the gate's heading, or reverse.
type Direction int8

const (
	DirectionAny     Direction = 0
	DirectionForward Direction = 1
	DirectionReverse Direction = -1
)

// GatePoint is one position as the gate of a Crossing rule sees it.
type GatePoint struct {
	// Gate identifies the gate's exact placement. Positions against two placements are never paired.
	// It is empty for a position the gate could not judge, which is paired with none.
	Gate string `json:"gate"`
	// Depth is the metres past the gate's centre plane, along its heading.
	Depth float64 `json:"depth"`
	// Side and Up are the offsets from the gate's centre, to the right of the heading and upwards,
	// with 1 at the edge of the opening.
	Side float64 `json:"side"`
	Up   float64 `json:"up"`
}

// before orders two different positions at one instant, so which one stands does not depend on which
// arrived first.
func (a GatePoint) before(b GatePoint) bool {
	return stdcmp.Or(stdcmp.Compare(a.Gate, b.Gate), stdcmp.Compare(a.Depth, b.Depth), stdcmp.Compare(a.Side, b.Side), stdcmp.Compare(a.Up, b.Up)) < 0
}

// CrossingInfo describes one passage through a gate.
type CrossingInfo struct {
	Direction Direction
	// At is the interpolated instant of the passage. Detection.At is the same instant unless the
	// two-edge latch had to stamp it one microsecond later.
	At time.Time
	// Side and Up are where in the opening the device passed (GatePoint).
	Side, Up float64
	// Gap is the time between the two positions the passage was found from: its worst-case error.
	Gap time.Duration
}

// finalizeCrossing evaluates one now-final position of a Crossing rule against the one before it.
// The path between the two is taken as straight and at constant speed. A passage is where that path
// goes through the gate's centre plane inside the opening; the plane itself belongs to the far side,
// so a position exactly on it is never counted twice.
//
// A passage is an instant, not a level. It raises, and the series' next position lowers it again
// before anything else is decided, so every passage has a raised edge of its own.
func (e *Engine) finalizeCrossing(key SeriesKey, r Rule, s pendingSample) {
	prev, ok := e.lastVal[key]
	if ok && !s.t.After(prev.time) {
		return // a second position at one instant: the first in the run's order stands
	}
	e.lastVal[key] = deltaState{time: s.t, gate: s.gate}
	if !ok {
		return
	}
	e.resolve(r, key, prev.time)
	if s.t.Sub(prev.time) > r.Gap {
		return
	}
	if c, crossed := crossing(prev.gate, s.gate, prev.time, s.t); crossed && (r.Direction == DirectionAny || r.Direction == c.Direction) {
		speed := (s.gate.Depth - prev.gate.Depth) / c.Gap.Seconds()
		if at, ok := e.latch(key, c.At); ok {
			e.out = append(e.out, e.stamp(Detection{RuleID: r.ID, Series: key.Series, Kind: r.Kind, At: at,
				Value: speed, HasValue: true, Unit: s.unit, Crossing: &c}))
		}
	}
}

// crossing is the passage between two positions, if there is one.
func crossing(a, b *GatePoint, at, bt time.Time) (CrossingInfo, bool) {
	if a == nil || b == nil || a.Gate != b.Gate || (a.Depth >= 0) == (b.Depth >= 0) {
		return CrossingInfo{}, false
	}
	f := a.Depth / (a.Depth - b.Depth)
	c := CrossingInfo{
		Direction: DirectionForward,
		Side:      a.Side + f*(b.Side-a.Side),
		Up:        a.Up + f*(b.Up-a.Up),
		Gap:       bt.Sub(at),
	}
	if b.Depth < 0 {
		c.Direction = DirectionReverse
	}
	c.At = at.Add(time.Duration(f * float64(c.Gap))).Truncate(time.Microsecond)
	return c, c.Side >= -1 && c.Side <= 1 && c.Up >= -1 && c.Up <= 1
}
