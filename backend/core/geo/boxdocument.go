// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package geo

import (
	"errors"
	"fmt"
	"math"
	"strconv"
)

// Bounds of a stored box, in metres. A frame is a plane, so a box far from the origin would stand at
// a visible angle to the ground under it.
const (
	MinBoxSideM     = 0.1
	MaxBoxSideM     = 10_000
	MaxBoxDistanceM = 10_000
)

// Decimal is a number written in JSON without an exponent, the way PostgreSQL stores it.
type Decimal float64

// MarshalJSON implements json.Marshaler.
func (d Decimal) MarshalJSON() ([]byte, error) {
	v := float64(d)
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return nil, fmt.Errorf("%v is not a finite number", v)
	}
	return strconv.AppendFloat(nil, v+0, 'f', -1, 64), nil // +0 turns -0 into 0
}

// BoxDocument is a box as a geofence stores it: the frame's numbers are part of the document, so
// evaluating it needs no second read and a later edit of the frame cannot change the past. Every
// number is required; a missing one is nil.
type BoxDocument struct {
	Frame          BoxFrameDocument  `json:"frame"`
	Center         BoxCenterDocument `json:"center"`
	HeadingDegrees *Decimal          `json:"headingDegrees"`
	Size           BoxSizeDocument   `json:"size"`
}

// BoxFrameDocument names a frame revision and carries its placement.
type BoxFrameDocument struct {
	Token           string   `json:"token"`
	Revision        int32    `json:"revision"`
	Latitude        *Decimal `json:"latitude"`
	Longitude       *Decimal `json:"longitude"`
	ElevationMeters *Decimal `json:"elevationMeters"`
	YawDegrees      *Decimal `json:"yawDegrees"`
}

// BoxCenterDocument is the box's centre in the frame, in metres.
type BoxCenterDocument struct {
	X *Decimal `json:"x"`
	Y *Decimal `json:"y"`
	Z *Decimal `json:"z"`
}

// BoxSizeDocument is the box's full extent, in metres.
type BoxSizeDocument struct {
	Depth  *Decimal `json:"depth"`
	Width  *Decimal `json:"width"`
	Height *Decimal `json:"height"`
}

// Placement reads the frozen numbers shared by local geofence shapes.
func (d BoxFrameDocument) Placement() (Frame, error) {
	for _, field := range []struct {
		name string
		from *Decimal
	}{
		{"frame.latitude", d.Latitude},
		{"frame.longitude", d.Longitude},
		{"frame.elevationMeters", d.ElevationMeters},
		{"frame.yawDegrees", d.YawDegrees},
	} {
		if field.from == nil {
			return Frame{}, fmt.Errorf("the geofence needs %s", field.name)
		}
	}
	frame := Frame{
		OriginLat:       float64(*d.Latitude),
		OriginLon:       float64(*d.Longitude),
		OriginElevation: float64(*d.ElevationMeters),
		YawDegrees:      float64(*d.YawDegrees),
	}
	return frame, frame.Validate()
}

// Box validates the document and returns the box it describes.
func (d BoxDocument) Box() (Box, error) {
	frame, err := d.Frame.Placement()
	if err != nil {
		return Box{}, err
	}
	b := Box{Frame: frame}
	for _, f := range []struct {
		name string
		from *Decimal
		to   *float64
	}{
		{"center.x", d.Center.X, &b.Center.X},
		{"center.y", d.Center.Y, &b.Center.Y},
		{"center.z", d.Center.Z, &b.Center.Z},
		{"headingDegrees", d.HeadingDegrees, &b.HeadingDegrees},
		{"size.depth", d.Size.Depth, &b.Depth},
		{"size.width", d.Size.Width, &b.Width},
		{"size.height", d.Size.Height, &b.Height},
	} {
		if f.from == nil {
			return Box{}, fmt.Errorf("the box needs %s", f.name)
		}
		*f.to = float64(*f.from)
	}
	if !(math.Hypot(b.Center.X, b.Center.Y) <= MaxBoxDistanceM && math.Abs(b.Center.Z) <= MaxBoxDistanceM) {
		return Box{}, fmt.Errorf("the box's centre must be within %d metres of the frame's origin", MaxBoxDistanceM)
	}
	if !(b.HeadingDegrees >= 0 && b.HeadingDegrees < 360) {
		return Box{}, errors.New("the box's heading must be from 0 up to but not including 360 degrees")
	}
	for _, side := range []float64{b.Depth, b.Width, b.Height} {
		if !(side >= MinBoxSideM && side <= MaxBoxSideM) {
			return Box{}, fmt.Errorf("each side of the box must be from %v to %d metres", MinBoxSideM, MaxBoxSideM)
		}
	}
	return b, nil
}
