// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package geo

import (
	"fmt"
	"math"
)

// WGS84 semi-major axis and first eccentricity squared.
const (
	wgs84A  = 6378137.0
	wgs84E2 = 6.69437999014e-3
)

// Frame is a local coordinate frame: metres from an origin on or above the WGS84 ellipsoid, in the
// plane that touches it there. With no yaw, x points east, y north and z up. YawDegrees turns the
// axes clockwise seen from above, so y points at that compass heading.
type Frame struct {
	OriginLat       float64
	OriginLon       float64
	OriginElevation float64
	YawDegrees      float64
}

// Local is a point in a Frame, in metres. Z is the height above the frame's origin.
type Local struct{ X, Y, Z float64 }

// Validate refuses a frame whose origin or turn is not a usable number.
func (f Frame) Validate() error {
	if err := (Position{Lat: f.OriginLat, Lon: f.OriginLon}).Validate(); err != nil {
		return fmt.Errorf("frame origin: %w", err)
	}
	if !(math.Abs(f.OriginElevation) <= 100_000) {
		return fmt.Errorf("frame origin elevation %v is not within 100000 metres of the ellipsoid", f.OriginElevation)
	}
	if !(f.YawDegrees >= 0 && f.YawDegrees < 360) {
		return fmt.Errorf("frame yaw %v is not in [0, 360) degrees", f.YawDegrees)
	}
	return nil
}

// meridian is the sine and cosine of a longitude. The 180 degree meridian has two spellings and is one
// line, with a sine of zero that the rounded number for pi misses.
func meridian(lon float64) (sin, cos float64) {
	if math.Abs(lon) == 180 {
		return 0, -1
	}
	return math.Sincos(lon * math.Pi / 180)
}

func ecef(lat, lon, h float64) (x, y, z float64) {
	sinLat, cosLat := math.Sincos(lat * math.Pi / 180)
	sinLon, cosLon := meridian(lon)
	n := wgs84A / math.Sqrt(1-wgs84E2*sinLat*sinLat)
	return (n + h) * cosLat * cosLon, (n + h) * cosLat * sinLon, (n*(1-wgs84E2) + h) * sinLat
}

// ToLocal places a position in the frame. elevation is metres above the ellipsoid.
func (f Frame) ToLocal(lat, lon, elevation float64) Local {
	x0, y0, z0 := ecef(f.OriginLat, f.OriginLon, f.OriginElevation)
	x, y, z := ecef(lat, lon, elevation)
	dx, dy, dz := x-x0, y-y0, z-z0
	sinLat, cosLat := math.Sincos(f.OriginLat * math.Pi / 180)
	sinLon, cosLon := meridian(f.OriginLon)
	east := -sinLon*dx + cosLon*dy
	north := -sinLat*cosLon*dx - sinLat*sinLon*dy + cosLat*dz
	up := cosLat*cosLon*dx + cosLat*sinLon*dy + sinLat*dz
	right, ahead := Turn(east, north, f.YawDegrees)
	return Local{X: right, Y: ahead, Z: up}
}

// ToGeodetic is the inverse of ToLocal.
func (f Frame) ToGeodetic(p Local) (lat, lon, elevation float64) {
	east, north := Turn(p.X, p.Y, -f.YawDegrees)
	sinLat, cosLat := math.Sincos(f.OriginLat * math.Pi / 180)
	sinLon, cosLon := meridian(f.OriginLon)
	x, y, z := ecef(f.OriginLat, f.OriginLon, f.OriginElevation)
	x += -sinLon*east - sinLat*cosLon*north + cosLat*cosLon*p.Z
	y += cosLon*east - sinLat*sinLon*north + cosLat*sinLon*p.Z
	z += cosLat*north + sinLat*p.Z

	// A fixed number of steps, so the answer never depends on a tolerance.
	r := math.Hypot(x, y)
	phi := math.Atan2(z, r*(1-wgs84E2))
	for range 6 {
		sin := math.Sin(phi)
		n := wgs84A / math.Sqrt(1-wgs84E2*sin*sin)
		phi = math.Atan2(z+wgs84E2*n*sin, r)
	}
	sin, cos := math.Sincos(phi)
	n := wgs84A / math.Sqrt(1-wgs84E2*sin*sin)
	// Along the ellipsoid normal, which stays exact at the poles where r is zero.
	elevation = r*cos + z*sin - n*(1-wgs84E2*sin*sin)
	return phi * 180 / math.Pi, math.Atan2(y, x) * 180 / math.Pi, elevation
}

// Turn expresses the vector (x, y) in axes turned clockwise by degrees: the first result is what
// lies to the right of that heading, the second what lies ahead of it.
func Turn(x, y, degrees float64) (right, ahead float64) {
	sin, cos := math.Sincos(degrees * math.Pi / 180)
	return x*cos - y*sin, x*sin + y*cos
}

// Box is an upright box in a frame. Depth is measured along HeadingDegrees (clockwise from the
// frame's y axis), width across it and height upward.
type Box struct {
	Frame          Frame
	Center         Local
	HeadingDegrees float64
	Depth          float64
	Width          float64
	Height         float64
}

// Relative places a position relative to the box's centre: ahead along its heading, right of it,
// and up, in metres.
func (b Box) Relative(lat, lon, elevation float64) (ahead, right, up float64) {
	p := b.Frame.ToLocal(lat, lon, elevation)
	right, ahead = Turn(p.X-b.Center.X, p.Y-b.Center.Y, b.HeadingDegrees)
	return ahead, right, p.Z - b.Center.Z
}

// Footprint is the box's outline as a closed GeoJSON ring of [longitude, latitude], for a map.
func (b Box) Footprint() [][]float64 {
	ring := make([][]float64, 0, 5)
	for _, c := range [5][2]float64{{-1, -1}, {1, -1}, {1, 1}, {-1, 1}, {-1, -1}} {
		x, y := Turn(c[0]*b.Width/2, c[1]*b.Depth/2, -b.HeadingDegrees)
		lat, lon, _ := b.Frame.ToGeodetic(Local{X: b.Center.X + x, Y: b.Center.Y + y, Z: b.Center.Z})
		ring = append(ring, []float64{lon, lat})
	}
	return ring
}
