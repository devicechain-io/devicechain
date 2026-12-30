// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"math"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/geo"
	"github.com/stretchr/testify/require"
)

func matchFixture(t *testing.T, x, y, z float64) (*buildingMatcher, buildingFix) {
	t.Helper()
	p := twoFloors(t, planWith(squareRoom))
	p.Floors[0].Rooms = append(p.Floors[0].Rooms, buildingRoom{
		Key: "east", Name: "East", Kind: "ROOM", Polygon: []planPoint{{4, 0}, {8, 0}, {8, 4}, {4, 4}},
	})
	plan, _, err := readBuildingDocument(planBytes(t, p), true)
	require.NoError(t, err)
	m := plan.prepareMatcher()
	f := buildingFix{Accuracy: new(0.2), Vertical: new(0.1)}
	f.At = time.Unix(100, 0)
	f.HasElevation = true
	f.Lat, f.Lon, f.Elevation = m.frame.ToGeodetic(geo.Local{X: x, Y: y, Z: z})
	return m, f
}

func TestMatchRequiresHeight(t *testing.T) {
	m, f := matchFixture(t, 2, 2, 1)
	f.HasElevation = false
	got := m.match(f, f.At, time.Minute)
	require.False(t, got.HasZ)
	require.InDelta(t, 2, got.Point.X, 0.001)
	require.Equal(t, floorUnknown, got.Reason)
	require.Empty(t, got.Floor)
	require.Empty(t, got.Room)
	f.HasElevation, f.Vertical = true, nil
	require.Equal(t, floorUnknown, m.match(f, f.At, time.Minute).Reason)
}

func TestMatchSharedWall(t *testing.T) {
	m, f := matchFixture(t, 4, 2, 1)
	f.Accuracy = new(0.0)
	got := m.match(f, f.At, time.Minute)
	require.Equal(t, "g", got.Floor)
	require.Empty(t, got.Room)
	require.Equal(t, roomUnknown, got.Reason)
}

func TestMatchAccuracy(t *testing.T) {
	m, f := matchFixture(t, 1, 2, 1)
	for _, r := range []*float64{nil, new(1.5), new(0.9999)} {
		f.Accuracy = r
		got := m.match(f, f.At, time.Minute)
		require.Equal(t, "g", got.Floor)
		require.Empty(t, got.Room)
		require.Equal(t, roomUnknown, got.Reason)
	}
}

func TestMatchEdgeInterior(t *testing.T) {
	m, f := matchFixture(t, 2, 2, 1)
	f.Accuracy = new(2.0) // tangent halfway along each edge, clear of all corners
	require.Equal(t, roomUnknown, m.match(f, f.At, time.Minute).Reason)
	f.Accuracy = new(1.999)
	require.Equal(t, "a", m.match(f, f.At, time.Minute).Room)
}

func TestMatchStale(t *testing.T) {
	m, f := matchFixture(t, 2, 1, 4)
	got := m.match(f, f.At.Add(time.Minute), time.Minute)
	require.Equal(t, "upper", got.Floor)
	require.Equal(t, "b", got.Room)
	require.Empty(t, got.Reason)
	require.InDelta(t, 1, got.Point.Y, 1e-6)
	require.InDelta(t, 4, got.Point.Z, 1e-6)
	got = m.match(f, f.At.Add(time.Minute+1), time.Minute)
	require.Equal(t, staleFix, got.Reason)
	require.Equal(t, time.Minute+1, got.Age)
	require.InDelta(t, 2, got.Point.X, 1e-6)
	require.Empty(t, got.Floor)
	require.Empty(t, got.Room)
}

func TestMatchFloorGap(t *testing.T) {
	p := twoFloors(t, planWith(squareRoom))
	p.Floors[1].Z = 4
	plan, _, err := readBuildingDocument(planBytes(t, p), true)
	require.NoError(t, err)
	m := plan.prepareMatcher()
	_, f := matchFixture(t, 2, 2, 3.5)
	got := m.match(f, f.At, time.Minute)
	require.Equal(t, floorUnknown, got.Reason)
	require.Empty(t, got.Floor)
	require.Empty(t, got.Room)
}

func TestMatchStack(t *testing.T) {
	for _, z := range []float64{2.95, 3, 3.05} {
		m, f := matchFixture(t, 2, 2, z)
		if z == 3 {
			f.Vertical = new(0.0)
		}
		require.Equal(t, floorUnknown, m.match(f, f.At, time.Minute).Reason)
	}
}

func TestMatchPreparedOnce(t *testing.T) {
	p, _, err := readBuildingDocument([]byte(planWith(squareRoom)), true)
	require.NoError(t, err)
	_, f := matchFixture(t, 2, 2, 1)
	m := p.prepareMatcher()
	var got buildingMatch
	allocs := testing.AllocsPerRun(50, func() { got = m.match(f, f.At, time.Minute) })
	require.Equal(t, "a", got.Room)
	require.Zero(t, allocs, "per-device allocations")
}

func TestMatchConcave(t *testing.T) {
	raw := planWith(secondRoom("[[0,0],[6,0],[6,2],[2,2],[2,6],[0,6]]"))
	p, _, err := readBuildingDocument([]byte(raw), true)
	require.NoError(t, err)
	m := p.prepareMatcher()
	for _, tc := range []struct {
		x, y, radius float64
		reason       string
	}{
		{3, 3, 0.2, outsideRooms},
		{1.4, 1.2, 1, roomUnknown}, // tangent to the re-entrant vertex
		{1.4, 1.2, 0.999, ""},
	} {
		_, f := matchFixture(t, tc.x, tc.y, 1)
		f.Accuracy = &tc.radius
		require.Equal(t, tc.reason, m.match(f, f.At, time.Minute).Reason)
	}
}

func TestMatchLongDiagonal(t *testing.T) {
	a, b := mmPoint{-6000000, -8000000}, mmPoint{6000000, 8000000}
	p := mmPoint{-800, 600}
	require.True(t, touchesWall(a, b, p, 1000, geo.PlanarSide([2]int64{a.x, a.y}, [2]int64{b.x, b.y}, [2]int64{p.x, p.y})))
	require.False(t, touchesWall(a, b, p, 999, geo.PlanarSide([2]int64{a.x, a.y}, [2]int64{b.x, b.y}, [2]int64{p.x, p.y})))
}

func TestMatchInvalid(t *testing.T) {
	m, f := matchFixture(t, 1, 1, 1)
	for _, v := range []float64{-1, math.NaN(), math.Inf(1), math.Inf(-1)} {
		bad := f
		bad.Accuracy = &v
		require.Equal(t, invalidFix, m.match(bad, f.At, time.Minute).Reason)
		bad = f
		bad.Vertical = &v
		require.Equal(t, invalidFix, m.match(bad, f.At, time.Minute).Reason)
	}
	require.Equal(t, invalidFix, m.match(f, f.At.Add(-1), time.Minute).Reason)
	require.Equal(t, invalidFix, m.match(f, f.At, -1).Reason)
	f.Lat = 91
	require.Equal(t, invalidFix, m.match(f, f.At, time.Minute).Reason)
	f.Lat, f.Elevation = 0, math.NaN()
	require.Equal(t, invalidFix, m.match(f, f.At, time.Minute).Reason)
}

// Rounding to millimetres moves the point away from the wall its circle reaches.
func TestMatchKeepsItsBoundsWhenRounded(t *testing.T) {
	p := twoFloors(t, planWith(squareRoom))
	p.Floors[0].Rooms = []buildingRoom{
		{Key: "low", Name: "Low", Kind: "ROOM", Polygon: []planPoint{{0, 0}, {6, 0}, {6, 3}}},
		{Key: "high", Name: "High", Kind: "ROOM", Polygon: []planPoint{{0, 0}, {6, 3}, {0, 3}}},
	}
	plan, _, err := readBuildingDocument(planBytes(t, p), true)
	require.NoError(t, err)
	m := plan.prepareMatcher()
	_, f := matchFixture(t, 3.00051, 1.49949, 1)
	f.Accuracy = new(0.001)
	require.Equal(t, roomUnknown, m.match(f, f.At, time.Minute).Reason)

	// 0.0996 m above the ground, give or take 0.1 m, reaches below it.
	_, f = matchFixture(t, 5, 1, 0.0996)
	got := m.match(f, f.At, time.Minute)
	require.Equal(t, floorUnknown, got.Reason)
	require.Empty(t, got.Room)
	// Exactly on a millimetre nothing is widened.
	_, f = matchFixture(t, 5, 1, 0.1)
	require.Equal(t, "low", m.match(f, f.At, time.Minute).Room)
}
