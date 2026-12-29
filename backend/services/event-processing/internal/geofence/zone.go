// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package geofence

import (
	"math"

	"github.com/devicechain-io/dc-microservice/geo"
)

type zone struct {
	frame    geo.Frame
	vertices int
	inside   func(geo.Local) bool
}

func compileZone(env geometryEnvelope) (geometry, error) {
	d, err := geo.DecodeZone(env.document, nil)
	if err != nil {
		return nil, err
	}
	return &zone{d.Frame, len(d.Zone.Points), d.Inside}, nil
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
