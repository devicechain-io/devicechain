// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package geofence

import (
	"errors"
	"math"
	"slices"

	"github.com/devicechain-io/dc-microservice/geo"
)

// zoneInput is private to the evaluator until the canonical documents land.
// Points are unclosed XY corners or ordered XYZ waypoints in local metres.
// The named revision travels with its placement, even on a cold replay.
type zoneInput struct {
	Frame  geo.BoxFrameDocument `json:"frame"`
	Points [][]*float64         `json:"points"`
	MinZ   *float64             `json:"minZ"`
	MaxZ   *float64             `json:"maxZ"`
	Radius float64              `json:"radius"`
}

type zone struct {
	frame    geo.Frame
	vertices int
	inside   func(geo.Local) bool
}

func compileZone(env geometryEnvelope) (geometry, error) {
	d := env.Zone
	if d == nil || d.Frame.Token == "" || d.Frame.Revision < 1 {
		return nil, errors.New("a zone needs a frozen frame revision")
	}
	frame, err := d.Frame.Placement()
	if err != nil {
		return nil, err
	}
	if env.Kind == KindPrism3D {
		if d.MinZ == nil || d.MaxZ == nil {
			return nil, errors.New("a prism needs both height limits")
		}
		corners := make([][2]float64, len(d.Points))
		for i, p := range d.Points {
			if len(p) != 2 || slices.Contains(p, nil) {
				return nil, errors.New("a prism corner needs X and Y")
			}
			corners[i] = [2]float64{*p[0], *p[1]}
		}
		base, err := geo.NewPlanarRing(corners)
		if err != nil {
			return nil, err
		}
		prism, err := geo.NewPrism(frame, base, *d.MinZ, *d.MaxZ)
		if err != nil {
			return nil, err
		}
		return &zone{frame, len(corners), prism.ContainsPoint}, nil
	}
	line := make([]geo.Local, len(d.Points))
	for i, p := range d.Points {
		if len(p) != 3 || slices.Contains(p, nil) {
			return nil, errors.New("a corridor waypoint needs X, Y and Z")
		}
		line[i] = geo.Local{X: *p[0], Y: *p[1], Z: *p[2]}
	}
	corridor, err := geo.NewCorridor(line, d.Radius)
	if err != nil {
		return nil, err
	}
	return &zone{frame, corridor.Vertices(), corridor.ContainsPoint}, nil
}

func (z *zone) contains(p Position) (bool, error) {
	if !p.valid() || math.IsInf(p.Elevation, 0) {
		return false, errNotFinite
	}
	if !p.hasHeight() {
		return false, ErrNoHeight
	}
	return z.inside(z.frame.ToLocal(p.Lat, p.Lon, p.Elevation)), nil
}

func (z *zone) vertexCount() int { return z.vertices }
func (*zone) prebuildIndex()     {}
