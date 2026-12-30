// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package geo

import (
	"math"
	"slices"
	"testing"
)

func TestPlanarRingRejectsCrossing(t *testing.T) {
	// Unequal lobes have nonzero signed area. The closing edge crosses the middle edge.
	if _, err := NewPlanarRing([][2]float64{{0, 0}, {4, 0}, {0, 2}, {3, 2}}); err == nil {
		t.Fatal("accepted a crossing ring")
	}
}

func TestPlanarRingValidation(t *testing.T) {
	for name, corners := range map[string][][2]float64{
		"short":     {{0, 0}, {1, 1}},
		"closed":    {{0, 0}, {2, 0}, {1, 1}, {0, 0}},
		"rounded":   {{0, 0}, {0.0004, 0}, {1, 0}, {0, 1}},
		"flat":      {{0, 0}, {1, 1}, {2, 2}},
		"backtrack": {{0, 0}, {2, 0}, {1, 0}, {0, 3}},
		"touch":     {{0, 0}, {4, 0}, {4, 4}, {2, 0}, {0, 4}},
		"beyond":    {{0, 0}, {6000, 8000.001}, {0, 1}},
		"huge":      {{0, 0}, {math.MaxFloat64, 1}, {1, 0}},
		"infinite":  {{0, 0}, {0, math.Inf(-1)}, {1, 0}},
		"nan":       {{0, 0}, {math.NaN(), 0}, {1, 0}},
	} {
		if _, err := NewPlanarRing(corners); err == nil {
			t.Errorf("accepted %s ring", name)
		}
	}
}

func TestPlanarRingLimits(t *testing.T) {
	// A full ring with collinear subdivisions, spanning the diameter.
	corners := [][2]float64{{-10000, 0}, {0, -10000}, {10000, 0}}
	for i := 1; i <= 61; i++ {
		corners = append(corners, [2]float64{5000 - 100*float64(i), 1})
	}
	r, err := NewPlanarRing(corners)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewPlanarRing(append(corners, [2]float64{-1200, 1})); err == nil {
		t.Fatal("accepted 65 corners")
	}
	if !r.Contains(10000.0004, 0) || !r.Contains(0, -5000) {
		t.Fatal("lost a boundary vertex or interior near the distance limit")
	}
	for _, x := range []float64{10000.0005, math.MaxFloat64, math.Inf(1), math.NaN()} {
		if r.Contains(x, 0) {
			t.Errorf("accepted x=%v", x)
		}
	}
}

func TestPlanarRingMillimetres(t *testing.T) {
	// 1.0005 * 1000 falls just below 1000.5 in binary. Plans round decimal ties out.
	r, err := NewPlanarRing([][2]float64{{-1.0005, 0}, {1.0005, 0}, {0, 1}})
	if err != nil {
		t.Fatal(err)
	}
	for _, sign := range []float64{-1, 1} {
		if !r.Contains(sign*1.001, 0) || r.Contains(sign*1.002, 0) {
			t.Errorf("wrong rounded corner at %v", sign*1.001)
		}
	}
}

func TestPlanarRingFixRounding(t *testing.T) {
	r, err := NewPlanarRing([][2]float64{{-2, -2}, {2, -2}, {2, 2}, {-2, 2}})
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range []float64{0.1234, 3.4567, -2, 2.0004, 2.0006} {
		// The old path rounded the fix exactly like a plan corner.
		p, ok := planPoint{x, 0.1234}.mm(millimetres)
		want := ok && p.x >= -2000 && p.x <= 2000
		if got := r.Contains(x, 0.1234); got != want {
			t.Errorf("x=%v: got %v, exact grid gave %v", x, got, want)
		}
	}
}

func TestPlanarRingContainsAllocations(t *testing.T) {
	result := testing.Benchmark(BenchmarkPlanarRingContains)
	// MemAllocs also counts what the runtime allocates beside the loop.
	if result.AllocsPerOp() != 0 {
		t.Errorf("Contains: %s %s", result, result.MemString())
	}
}

func BenchmarkPlanarRingContains(b *testing.B) {
	r, err := NewPlanarRing([][2]float64{{-2, -2}, {2, -2}, {2, 2}, {-2, 2}})
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		r.Contains(0.1234, 0.5678)
	}
}

func TestPrismConcavity(t *testing.T) {
	corners := [][2]float64{{0, 0}, {4, 0}, {4, 2}, {2, 2}, {2, 4}, {0, 4}}
	for range 2 {
		slices.Reverse(corners)
		r, err := NewPlanarRing(corners)
		if err != nil {
			t.Fatal(err)
		}
		p, err := NewPrism(Frame{}, r, -1, 1)
		if err != nil {
			t.Fatal(err)
		}
		for _, xy := range [][2]float64{{1, 2}, {3, 1}, {2.0004, 3}, {4, 2}, {2, 2}, {0, 3}, {3, 0}} {
			if !p.ContainsPoint(Local{X: xy[0], Y: xy[1]}) {
				t.Errorf("excluded interior or wall at %v", xy)
			}
		}
		for _, xy := range [][2]float64{{2.5, 2.5}, {2.0005, 3}, {-1, 2}, {5, 0}} {
			if p.ContainsPoint(Local{X: xy[0], Y: xy[1]}) {
				t.Errorf("included exterior at %v", xy)
			}
		}
	}
}

func TestPrismRotatedFrame(t *testing.T) {
	r, err := NewPlanarRing([][2]float64{{-1, 4}, {1, 4}, {1, 6}, {-1, 6}})
	if err != nil {
		t.Fatal(err)
	}
	frame := Frame{OriginLat: 47, OriginLon: 8, OriginElevation: 400, YawDegrees: 90}
	p, err := NewPrism(frame, r, 2, 4)
	if err != nil {
		t.Fatal(err)
	}
	// Five metres east is ahead in this frame. Five metres north is to the left.
	frame.YawDegrees = 0
	if !p.Contains(frame.ToGeodetic(Local{X: 5, Z: 3})) || p.Contains(frame.ToGeodetic(Local{Y: 5, Z: 3})) {
		t.Fatal("prism should face east")
	}
}

func TestPrismHeight(t *testing.T) {
	r, err := NewPlanarRing([][2]float64{{0, 0}, {2, 0}, {0, 2}})
	if err != nil {
		t.Fatal(err)
	}
	for _, band := range [][2]float64{{1, 1}, {2, 1}, {math.NaN(), 2}, {0, math.NaN()}, {-10001, 0}, {0, 10001}, {0, math.Inf(1)}} {
		if _, err := NewPrism(Frame{}, r, band[0], band[1]); err == nil {
			t.Errorf("accepted band %v", band)
		}
	}
	if _, err := NewPrism(Frame{YawDegrees: 360}, r, 0, 1); err == nil {
		t.Fatal("accepted invalid frame")
	}
	if _, err := NewPrism(Frame{}, PlanarRing{}, 0, 1); err == nil {
		t.Fatal("accepted uninitialized ring")
	}
	p, err := NewPrism(Frame{}, r, -2, 3)
	if err != nil {
		t.Fatal(err)
	}
	for _, z := range []float64{-2, 0, 3} {
		if !p.ContainsPoint(Local{X: 1, Y: 1, Z: z}) {
			t.Errorf("excluded wall at z=%v", z)
		}
	}
	for _, z := range []float64{math.NaN(), -2.0001, 3.0001, math.Inf(1)} {
		if p.ContainsPoint(Local{X: 0.5, Y: 0.5, Z: z}) {
			t.Errorf("included z=%v", z)
		}
	}
}
