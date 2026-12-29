// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package geo

import (
	"math"
	"testing"
)

func near(t *testing.T, what string, got, want, tolerance float64) {
	t.Helper()
	if math.Abs(got-want) > tolerance {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}

func TestFrameRoundTrip(t *testing.T) {
	for _, f := range []Frame{
		{OriginLat: 35.25, OriginLon: -115.75, OriginElevation: 800},
		{OriginLat: -33.9, OriginLon: 179.9999, OriginElevation: -20, YawDegrees: 237.5},
		{OriginLat: 89.9999, OriginLon: 10, YawDegrees: 90},
		{OriginLat: 90, OriginLon: 0},
	} {
		for _, p := range []Local{{}, {X: 112, Y: -56, Z: 33}, {X: -4000, Y: 9000, Z: 1200}} {
			lat, lon, elevation := f.ToGeodetic(p)
			got := f.ToLocal(lat, lon, elevation)
			near(t, "x", got.X, p.X, 1e-6)
			near(t, "y", got.Y, p.Y, 1e-6)
			near(t, "z", got.Z, p.Z, 1e-6)
		}
	}
}

func TestFrameAxes(t *testing.T) {
	f := Frame{OriginLat: 47, OriginLon: 8, OriginElevation: 400}
	north := f.ToLocal(47.001, 8, 400)
	near(t, "north y", north.Y, 111.18, 0.05) // one thousandth of a degree of latitude at 47 N
	near(t, "north x", north.X, 0, 1e-6)
	if east := f.ToLocal(47, 8.001, 400); east.X < 75 || math.Abs(east.Y) > 0.01 {
		t.Errorf("a position to the east is at %+v", east)
	}
	near(t, "up", f.ToLocal(47, 8, 425).Z, 25, 1e-6)

	f.YawDegrees = 90 // y now points east
	turned := f.ToLocal(47.001, 8, 400)
	near(t, "north seen from a frame facing east", turned.X, -north.Y, 1e-6)
	near(t, "north is not ahead", turned.Y, 0, 1e-6)
}

func TestBoxRelativeAndFootprint(t *testing.T) {
	b := Box{Frame: Frame{OriginLat: 47, OriginLon: 8, YawDegrees: 30}, Center: Local{X: 100, Y: 50, Z: 10},
		HeadingDegrees: 60, Depth: 2, Width: 10, Height: 6}
	// The box faces due east: 30 degrees of frame and 60 of its own.
	lat, lon, elevation := b.Frame.ToGeodetic(b.Center)
	ahead, right, up := b.Relative(lat, lon, elevation)
	near(t, "ahead", ahead, 0, 1e-6)
	near(t, "right", right, 0, 1e-6)
	near(t, "up", up, 0, 1e-6)
	if ahead, right, _ = b.Relative(lat, lon+1e-5, elevation); ahead < 0.7 || math.Abs(right) > 0.01 {
		t.Errorf("a step east is %v ahead and %v right", ahead, right)
	}
	ring := b.Footprint()
	if len(ring) != 5 || ring[0][0] != ring[4][0] || ring[0][1] != ring[4][1] {
		t.Fatalf("the footprint is not a closed ring of four corners: %v", ring)
	}
	for _, c := range ring {
		ahead, right, _ := b.Relative(c[1], c[0], elevation)
		near(t, "corner depth", math.Abs(ahead), 1, 1e-3)
		near(t, "corner width", math.Abs(right), 5, 1e-3)
	}
	if err := ValidateClosedRing(ring); err != nil {
		t.Errorf("the footprint is not a valid boundary: %v", err)
	}
}

func TestFrameValidate(t *testing.T) {
	good := Frame{OriginLat: 1, OriginLon: 2, OriginElevation: 3, YawDegrees: 359.9}
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*Frame){
		func(f *Frame) { f.OriginLat = 91 },
		func(f *Frame) { f.OriginLon = math.NaN() },
		func(f *Frame) { f.OriginElevation = math.Inf(1) },
		func(f *Frame) { f.YawDegrees = 360 },
		func(f *Frame) { f.YawDegrees = math.NaN() },
	} {
		f := good
		change(&f)
		if f.Validate() == nil {
			t.Errorf("%+v was accepted", f)
		}
	}
}

// The two spellings of the 180 degree meridian are one place.
func TestToLocalAtTheAntimeridian(t *testing.T) {
	for _, origin := range []float64{180, -180, 179.9} {
		f := Frame{OriginLat: 5, OriginLon: origin}
		if east, west := f.ToLocal(5, 180, 3), f.ToLocal(5, -180, 3); east != west {
			t.Errorf("origin %v: %+v and %+v", origin, east, west)
		}
	}
}

// Going straight up over the origin does not move a position off it, however the meridian is spelled:
// a gate there would read the smallest step to one side as a passage.
func TestStraightUpStaysOverTheOrigin(t *testing.T) {
	for _, origin := range []float64{-180, 0, 180} {
		for _, lon := range []float64{origin, -origin} {
			b := Box{Frame: Frame{OriginLon: origin}, HeadingDegrees: 90, Depth: 1, Width: 4, Height: 4}
			for _, height := range []float64{0, 1, 0.3, -1, 1234.5} {
				if ahead, _, up := b.Relative(0, lon, height); ahead != 0 || math.Abs(up-height) > 1e-6 {
					t.Errorf("origin %v, longitude %v, height %v: %v ahead, %v up", origin, lon, height, ahead, up)
				}
			}
		}
	}
}

func TestBoxMissingFrameField(t *testing.T) {
	if _, err := (BoxDocument{}).Box(); err == nil || err.Error() != "the geofence needs frame.latitude" {
		t.Fatalf("missing latitude: %v", err)
	}
}
