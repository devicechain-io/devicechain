// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"fmt"
	"testing"
)

func TestBuildingPoint(t *testing.T) {
	r := buildingRoom{Polygon: []planPoint{{0, 0}, {4, 0}, {4, 2}, {2, 2}, {2, 4}, {0, 4}}}
	if !r.contains(1, 2) || !r.contains(2.0004, 3) || !r.contains(4, 2) || r.contains(2.0005, 3) || r.contains(-1, 2) {
		t.Fatal("concavity, wall or vertex classification")
	}
}

// Test geometry directly: even minimal JSON pairs plus 2000 room
// headers exceed 1 MiB. Alternate heights to keep 124,000 walls active.
func TestBuildingFullFloor(t *testing.T) {
	var rooms []buildingRoom
	for i := range 2000 {
		r := buildingRoom{Key: fmt.Sprint(i), Name: "Lab", Kind: "ROOM"}
		x := float64(1999 - i)
		r.Polygon = []planPoint{{x, 0}, {x + 1, 0}}
		for j := range 62 {
			r.Polygon = append(r.Polygon, planPoint{x + float64(61-j)/61, float64(1 + j%2)})
		}
		rooms = append(rooms, r)
	}
	b := PlanBackdrop{WidthPx: 2000, HeightPx: 2, Origin: planPoint{0, 2}, MetresPerPixel: 1}
	if err := validateRooms(rooms, b, make(map[string]bool)); err != nil {
		t.Fatal(err)
	}
	if validateRooms(append(rooms, buildingRoom{}), b, make(map[string]bool)) == nil {
		t.Fatal("accepted 2001 rooms")
	}
	rooms[0].Polygon = append(rooms[0].Polygon, planPoint{1999, 1})
	if validateRooms(rooms, b, make(map[string]bool)) == nil {
		t.Fatal("accepted 65 corners")
	}
}
