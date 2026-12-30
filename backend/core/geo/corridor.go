// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package geo

import (
	"fmt"
	"math"
	"slices"

	"github.com/golang/geo/r3"
)

// Corridor limits in a local frame. Reach includes the radius in every direction.
const (
	MaxCorridorWaypoints = 64
	MaxCorridorReachM    = MaxBoxDistanceM
	MinCorridorRadiusM   = 0.1
	MaxCorridorRadiusM   = 100
)

// Corridor is the union of the closed tubes around successive segments of a
// line in local metres. Each segment has a round cap at both ends.
type Corridor struct {
	line    []Local
	radiusM float64
}

// NewCorridor validates and copies an ordered line of waypoints in one Frame.
func NewCorridor(line []Local, radiusM float64) (*Corridor, error) {
	if len(line) < 2 || len(line) > MaxCorridorWaypoints {
		return nil, fmt.Errorf("a corridor needs 2 to %d waypoints", MaxCorridorWaypoints)
	}
	if !(radiusM >= MinCorridorRadiusM && radiusM <= MaxCorridorRadiusM) {
		return nil, fmt.Errorf("corridor radius must be from %v to %d metres", MinCorridorRadiusM, MaxCorridorRadiusM)
	}
	// The ball of permitted centres is convex, so checking the endpoints
	// also bounds every point between them. The positive test rejects NaN.
	for i, p := range line {
		if !(math.Hypot(math.Hypot(p.X, p.Y), p.Z) <= MaxCorridorReachM-radiusM) {
			return nil, fmt.Errorf("corridor waypoint %d including radius must be within %d metres of the frame origin", i, MaxCorridorReachM)
		}
		if i > 0 && p == line[i-1] {
			return nil, fmt.Errorf("corridor waypoint %d repeats the preceding point", i)
		}
	}
	return &Corridor{line: slices.Clone(line), radiusM: radiusM}, nil
}

// Vertices counts all waypoints, including both ends, for the geometry cache.
func (c *Corridor) Vertices() int { return len(c.line) }

// ContainsPoint includes the boundary. Supply a complete fix placed by
// Frame.ToLocal in the same frame as the waypoints.
func (c *Corridor) ContainsPoint(p Local) bool {
	for i := 1; i < len(c.line); i++ {
		a, b := r3.Vector(c.line[i-1]), r3.Vector(c.line[i])
		d := b.Sub(a)
		projection := r3.Vector(p).Sub(a).Dot(d)
		length2 := d.Norm2()

		// Clamp the projection to this segment. Use the endpoints directly
		// to avoid rounding at a cap and division if length² underflows.
		nearest := a
		if projection >= length2 {
			nearest = b
		} else if projection > 0 {
			nearest = a.Add(d.Mul(projection / length2))
		}
		if r3.Vector(p).Sub(nearest).Norm2() <= c.radiusM*c.radiusM {
			return true
		}
	}
	return false
}
