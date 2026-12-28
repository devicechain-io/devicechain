// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package geo

import (
	"math"
	"testing"
)

func mustCorridor(t *testing.T, line []Local, radiusM float64) *Corridor {
	t.Helper()
	c, err := NewCorridor(line, radiusM)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestCorridorFiniteSegments(t *testing.T) {
	c := mustCorridor(t, []Local{{}, {X: 10}, {X: 10, Y: 10}}, 1)
	for _, p := range []Local{{X: -2}, {X: 12}, {X: 10, Y: -2}, {X: 10, Y: 12}} {
		if c.ContainsPoint(p) {
			t.Errorf("extension beyond a segment admitted %v", p)
		}
	}
}

func TestCorridorRamp(t *testing.T) {
	c := mustCorridor(t, []Local{{}, {X: 6, Z: 8}}, 1)
	// (3, 0, 5.5) is 1.5 m above the ramp at x=3 but only 0.9 m
	// perpendicular to it. The point 2 m above is 1.2 m away.
	if !c.ContainsPoint(Local{X: 3, Z: 5.5}) {
		t.Error("missed a point within a metre of the sloping segment")
	}
	if c.ContainsPoint(Local{X: 3, Z: 6}) {
		t.Error("accepted a point too high above the ramp")
	}
}

func TestCorridorRoundEnds(t *testing.T) {
	c := mustCorridor(t, []Local{{}, {Y: 10}}, 1)
	for _, p := range []Local{{X: 0.5, Y: -0.5}, {Y: 10.5, Z: 0.5}} {
		if !c.ContainsPoint(p) {
			t.Errorf("missed %v inside a round end", p)
		}
	}
	if c.ContainsPoint(Local{X: 0.8, Y: -0.8}) {
		t.Error("admitted the corner of a square cap")
	}
}

func TestCorridorBoundary(t *testing.T) {
	c := mustCorridor(t, []Local{{}, {X: 10}}, 5)
	for _, p := range []Local{{X: 5, Y: 3, Z: 4}, {X: -3, Y: 4}, {X: 15}} {
		if !c.ContainsPoint(p) {
			t.Errorf("excluded boundary point %v", p)
		}
	}
	if c.ContainsPoint(Local{X: 5, Z: math.Nextafter(5, 6)}) {
		t.Error("admitted the first float beyond the boundary")
	}
}

func TestCorridorBend(t *testing.T) {
	line := []Local{{}, {X: 10}, {X: 10, Y: 10}}
	c := mustCorridor(t, line, 1)
	line[1] = Local{Y: 10}
	for _, p := range []Local{{X: 5}, {X: 10.6, Y: -0.6}, {X: 10, Y: 5}} {
		if !c.ContainsPoint(p) {
			t.Errorf("missed %v on the original route", p)
		}
	}
	if c.ContainsPoint(Local{X: 5, Y: 5}) {
		t.Error("cut across the bend")
	}
}

func TestCorridorVerticalInFrame(t *testing.T) {
	f := Frame{OriginLat: 35, OriginLon: -115, YawDegrees: 80}
	c := mustCorridor(t, []Local{{X: 12, Y: 6}, {X: 12, Y: 6, Z: 20}}, 0.1)
	for _, x := range []float64{12, 12.2} {
		p := f.ToLocal(f.ToGeodetic(Local{X: x, Y: 6, Z: 15}))
		if got := c.ContainsPoint(p); got != (x == 12) {
			t.Errorf("vertical containment at %v = %v", p, got)
		}
	}
}

func TestCorridorLimits(t *testing.T) {
	line := make([]Local, 65)
	for i := range line {
		line[i].X = float64(i)
	}
	for _, tc := range []struct {
		name string
		line []Local
		r    float64
	}{
		{"empty", nil, 1},
		{"single", line[:1], 1},
		{"over cap", line, 1},
		{"repeat", []Local{{}, {Z: 1}, {Z: 1}}, 1},
		{"zero", line[:2], 0},
		{"negative", line[:2], -1},
		{"too small", line[:2], math.Nextafter(0.1, 0)},
		{"too large", line[:2], math.Nextafter(100, 101)},
		{"XY reach", []Local{{}, {X: 6000, Y: 8000}}, 1},
		{"XYZ reach", []Local{{X: 9900, Z: 1}, {}}, 100},
		{"Z reach", []Local{{}, {Z: -9999.5}}, 1},
	} {
		if _, err := NewCorridor(tc.line, tc.r); err == nil {
			t.Errorf("accepted %s", tc.name)
		}
	}
	// A route can double back. Every visit costs a vertex.
	line[63] = line[0]
	if got := mustCorridor(t, line[:64], 0.1).Vertices(); got != 64 {
		t.Errorf("64 waypoints cost %d vertices", got)
	}
	if got := mustCorridor(t, []Local{{}, {X: 5940, Z: 7920}}, 100).Vertices(); got != 2 {
		t.Errorf("two waypoints at maximum reach cost %d vertices", got)
	}
}

func TestCorridorFiniteValues(t *testing.T) {
	line := []Local{{}, {X: 1}}
	c := mustCorridor(t, line, 1)
	for _, v := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		if _, err := NewCorridor(line, v); err == nil {
			t.Errorf("accepted radius %v", v)
		}
		for _, p := range []Local{{X: v}, {Y: v}, {Z: v}} {
			if _, err := NewCorridor([]Local{{}, p}, 1); err == nil {
				t.Errorf("accepted waypoint %v", p)
			}
			if c.ContainsPoint(p) {
				t.Errorf("accepted query %v", p)
			}
		}
	}
}
