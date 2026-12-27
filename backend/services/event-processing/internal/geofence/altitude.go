// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package geofence

import (
	"errors"
	"fmt"
	"math"
)

// altitudeBand is a fence's lowest and highest height, in metres above the WGS84 ellipsoid. Both
// ends are inside, like every other fence boundary.
type altitudeBand struct {
	MinMeters *float64 `json:"minMeters"`
	MaxMeters *float64 `json:"maxMeters"`
}

// prism is a polygon with a height range.
type prism struct {
	*polygon2D
	lowest, highest float64
}

// compileFlat compiles a 2D fence. A height range on one is refused: ignoring it would evaluate a
// fence somebody gave a ceiling as if it had none.
func compileFlat(env geometryEnvelope) (geometry, error) {
	if env.Altitude != nil {
		return nil, fmt.Errorf("a %s fence carries a height range", KindPolygon2D)
	}
	return compilePolygon2D(env.Geometry)
}

func compilePrism(env geometryEnvelope) (geometry, error) {
	if env.Altitude == nil || env.Altitude.MinMeters == nil || env.Altitude.MaxMeters == nil {
		return nil, errors.New("the height range needs both a lowest and a highest height")
	}
	lowest, highest := *env.Altitude.MinMeters, *env.Altitude.MaxMeters
	if !(lowest < highest) { // also refuses NaN
		return nil, fmt.Errorf("the lowest height %v is not below the highest %v", lowest, highest)
	}
	footprint, err := compilePolygon2D(env.Geometry)
	if err != nil {
		return nil, err
	}
	return &prism{polygon2D: footprint.(*polygon2D), lowest: lowest, highest: highest}, nil
}

// contains answers from the footprint first: a position outside it is outside at every height, so
// only a position inside the footprint needs a height at all.
func (p *prism) contains(pos Position) (bool, error) {
	in, err := p.polygon2D.contains(pos)
	if err != nil || !in {
		return false, err
	}
	if !pos.HasElevation || math.IsNaN(pos.Elevation) {
		return false, ErrNoHeight
	}
	return pos.Elevation >= p.lowest && pos.Elevation <= p.highest, nil
}
