// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package geofence

import (
	"errors"
	"math"

	"github.com/devicechain-io/dc-microservice/geo"
)

// box is an upright box in a local frame.
type box struct {
	geo.Box
	id string // boxID
}

func compileBox(env geometryEnvelope) (geometry, error) {
	if env.Box == nil {
		return nil, errors.New("the box is missing")
	}
	b, err := env.Box.Box()
	if err != nil {
		return nil, err
	}
	return &box{Box: b, id: boxID(b)}, nil
}

// contains answers from the outline first, so a position beside the box needs no height. Every face
// is inside. Without a height the outline is judged at the height of the box's centre; the difference
// a real height would make is at most two millimetres per metre at the distances a frame allows.
func (b *box) contains(pos Position) (bool, error) {
	if !pos.valid() {
		return false, errNotFinite
	}
	hasHeight := pos.hasHeight()
	elevation := pos.Elevation
	if !hasHeight {
		_, _, elevation = b.Frame.ToGeodetic(b.Center)
	}
	ahead, right, up := b.Relative(pos.Lat, pos.Lon, elevation)
	if math.Abs(ahead) > b.Depth/2 || math.Abs(right) > b.Width/2 {
		return false, nil
	}
	if !hasHeight {
		return false, ErrNoHeight
	}
	return math.Abs(up) <= b.Height/2, nil
}

// vertices prices a box for the compiled-geometry budget: its corners.
func (b *box) vertexCount() int { return 8 }
func (b *box) prebuildIndex()   {}
