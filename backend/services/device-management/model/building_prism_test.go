// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"math"
	"slices"
	"testing"

	"github.com/devicechain-io/dc-microservice/geo"
	"github.com/stretchr/testify/require"
)

func stackedPrismPlan(t *testing.T) *buildingPlan {
	t.Helper()
	p := twoFloors(t, planWith(squareRoom))
	p.Frame.YawDegrees = 90
	p.Floors[1].Z, p.Floors[1].Height = 3.1, 4.2
	p.Floors[1].Rooms[0].Polygon = []planPoint{{1, 1}, {7, 1}, {7, 2}, {3, 2}, {3, 5}, {1, 5}}
	lower := p.Floors[0]
	lower.Key, lower.Order, lower.Z, lower.Height = "cellar", -1, -2.5, 2.5
	lower.Rooms = []buildingRoom{{Key: "c", Name: "Store", Kind: "ROOM", Polygon: slices.Clone(p.Floors[1].Rooms[0].Polygon)}}
	slices.Reverse(lower.Rooms[0].Polygon)
	p.Floors = append(p.Floors, lower)
	plan, _, err := readBuildingDocument(planBytes(t, p), true)
	require.NoError(t, err)
	return plan
}

func decodedRoomPrism(t *testing.T, p *buildingPlan, key string) *geo.ZoneDocument {
	t.Helper()
	raw, err := p.roomPrism(key)
	require.NoError(t, err)
	doc, err := geo.DecodeZone([]byte(raw), nil)
	require.NoError(t, err)
	require.Equal(t, geo.KindPrism3D, doc.Kind)
	return doc
}

func TestRoomPrismFrame(t *testing.T) {
	p := stackedPrismPlan(t)
	doc := decodedRoomPrism(t, p, "b")
	require.Equal(t, p.Frame.Token, doc.Zone.Frame.Token)
	require.Equal(t, p.Frame.Revision, doc.Zone.Frame.Revision)
	require.Equal(t, p.Frame.geoFrame(), doc.Frame)
	// The long arm points south at 90 degrees. A fix in its notch is outside.
	for _, y := range []float64{1.5, 4} {
		lat, lon, elev := p.Frame.geoFrame().ToGeodetic(geo.Local{X: 6, Y: y, Z: 5})
		require.Equal(t, y == 1.5, doc.Inside(doc.Frame.ToLocal(lat, lon, elev)))
	}
	raw, err := p.roomPrism("b")
	require.NoError(t, err)
	again, count, err := canonicalZone(raw, nil)
	require.NoError(t, err)
	require.Equal(t, 7, count)
	require.Equal(t, raw, again)
}

func TestRoomPrismHeights(t *testing.T) {
	p := stackedPrismPlan(t)
	for _, tc := range []struct {
		key      string
		min, max float64
	}{
		{"c", -2.5, 0}, {"a", 0, 3}, {"b", 3.1, 7.3},
	} {
		doc := decodedRoomPrism(t, p, tc.key)
		below := math.Nextafter(tc.min, math.Inf(-1))
		above := math.Nextafter(tc.max, math.Inf(1))
		for _, z := range []float64{below, tc.min, tc.max, above} {
			got := doc.Inside(geo.Local{X: 2, Y: 2, Z: z})
			require.Equal(t, z >= tc.min && z <= tc.max, got, "room %s at z=%v", tc.key, z)
		}
	}
}

func TestRoomPrismGrid(t *testing.T) {
	p := stackedPrismPlan(t)
	for _, floor := range p.Floors {
		room := floor.Rooms[0]
		doc := decodedRoomPrism(t, p, room.Key)
		for x := -1.0; x <= 8; x += 0.5 {
			for y := -1.0; y <= 6; y += 0.5 {
				q := geo.Local{X: x, Y: y, Z: floor.Z + 1}
				want := room.contains(x, y)
				require.Equal(t, want, doc.Inside(q), "room %s at %v", room.Key, q)
				if room.Key != "a" {
					require.Equal(t, x >= 1 && x <= 7 && y >= 1 && y <= 5 && (x <= 3 || y <= 2), want, "at %v", q)
				}
			}
		}
	}
}

func TestRoomPrismRefusal(t *testing.T) {
	p := stackedPrismPlan(t)
	p.Floors[1].Rooms[0].Polygon = []planPoint{{0, 0}, {4, 4}, {0, 2}, {3, 0}}
	for _, key := range []string{"b", "missing"} {
		raw, err := p.roomPrism(key)
		require.Empty(t, raw)
		require.ErrorContains(t, err, "room "+key)
		require.NotErrorAs(t, err, new(*RoomRefusal))
	}
}

func TestRoomDecimalWall(t *testing.T) {
	r := buildingRoom{Polygon: []planPoint{{0, 0}, {2.003, 0}, {2.003, 2}, {0, 2}}}
	require.True(t, r.contains(2.003, 1))
	require.True(t, r.contains(2.0034, 1))
	// Scaling 2.0035 by 1000 in binary falls just short of 2003.5.
	require.False(t, r.contains(2.0035, 1))
}
