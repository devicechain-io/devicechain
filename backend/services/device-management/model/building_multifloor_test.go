// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func twoFloors(t *testing.T, raw string) buildingPlan {
	t.Helper()
	var p buildingPlan
	require.NoError(t, json.Unmarshal([]byte(raw), &p))
	p.SchemaVersion = 2
	upper := p.Floors[0]
	upper.Key, upper.Order, upper.Z = "upper", 1, 3
	upper.Rooms = append([]buildingRoom{}, upper.Rooms...)
	if len(upper.Rooms) > 0 {
		upper.Rooms[0].Key = "b"
	}
	p.Floors = append(p.Floors, upper)
	return p
}

func planBytes(t *testing.T, p buildingPlan) []byte {
	t.Helper()
	raw, err := json.Marshal(p)
	require.NoError(t, err)
	return raw
}

func TestBuildingV1RoundTrip(t *testing.T) {
	raw := planWith(squareRoom)
	want := strings.NewReplacer(" Ground ", "Ground", " G ", "G", " Office ", "Office",
		`"token":"site","id":"91"`, `"id":"91","token":"site"`).Replace(raw)
	_, doc, err := readBuildingDocument([]byte(raw), true)
	require.NoError(t, err)
	require.Equal(t, want, string(doc))
	_, saved, err := decodeBuildingPlan(doc, false)
	require.NoError(t, err)
	require.Equal(t, doc, saved)
	p := twoFloors(t, raw)
	p.SchemaVersion = 1
	_, _, err = readBuildingDocument(planBytes(t, p), false)
	require.Error(t, err)
}

func TestBuildingStackedRooms(t *testing.T) {
	p := twoFloors(t, planWith(squareRoom))
	read, doc, err := readBuildingDocument(planBytes(t, p), true)
	require.NoError(t, err)
	require.Equal(t, "Office", read.Floors[1].Rooms[0].Name)
	_, again, err := readBuildingDocument(doc, true)
	require.NoError(t, err)
	require.Equal(t, doc, again)

	p.Floors[1].Rooms[0].Key = "a"
	_, _, err = readBuildingDocument(planBytes(t, p), false)
	require.ErrorContains(t, err, "upper")
	require.ErrorContains(t, err, "room a ")
}

func TestBuildingBasement(t *testing.T) {
	p := twoFloors(t, planWith(squareRoom))
	p.Floors[1].Order, p.Floors[1].Z = -1, -3.0005
	read, _, err := readBuildingDocument(planBytes(t, p), true)
	require.NoError(t, err)
	require.Equal(t, -3.001, read.Floors[1].Z)
	require.Equal(t, -1, read.Floors[1].Order)
}

func TestBuildingStoreys(t *testing.T) {
	for _, change := range []func(*planFloor){
		func(f *planFloor) { f.Z = 2.9994 },
		func(f *planFloor) { f.Z = -4 },
		func(f *planFloor) { f.Order = 0 },
		func(f *planFloor) { f.Key = "g" },
		func(f *planFloor) { f.Height = 0 },
		func(f *planFloor) { f.Backdrop.WidthPx = 0 },
	} {
		p := twoFloors(t, planDraft)
		change(&p.Floors[1])
		_, _, err := readBuildingDocument(planBytes(t, p), false)
		require.ErrorContains(t, err, p.Floors[1].Key)
	}
	p := twoFloors(t, planDraft)
	p.Floors[0].Order = -1
	_, _, err := readBuildingDocument(planBytes(t, p), false)
	require.Error(t, err)
	p.Floors[0].Order, p.Floors[0].Z = 0, 0.001
	_, _, err = readBuildingDocument(planBytes(t, p), false)
	require.Error(t, err)
}

func TestBuildingFloorLimit(t *testing.T) {
	p := twoFloors(t, planDraft)
	for i := 2; i <= 60; i++ {
		f := p.Floors[0]
		f.Key, f.Order, f.Z = fmt.Sprintf("f%d", i), i, float64(i*4)
		p.Floors = append(p.Floors, f)
	}
	_, _, err := readBuildingDocument(planBytes(t, p), false)
	require.Error(t, err)
	p.Floors = p.Floors[:60]
	_, _, err = readBuildingDocument(planBytes(t, p), false)
	require.NoError(t, err)
	_, _, err = readBuildingDocument(planBytes(t, p), true)
	require.Error(t, err)
	p.Floors[59].Order = 58
	_, _, err = readBuildingDocument(planBytes(t, p), false)
	require.ErrorContains(t, err, "f59")
}

func TestBuildingDocumentBudget(t *testing.T) {
	p := twoFloors(t, planWith(squareRoom))
	p.Floors[1].Rooms = []buildingRoom{}
	raw := planBytes(t, p)
	raw = append(raw, strings.Repeat(" ", 1<<20-len(raw))...)
	_, _, err := readBuildingDocument(raw, true)
	require.NoError(t, err)
	_, _, err = readBuildingDocument(append(raw, ' '), true)
	require.Error(t, err)
}

func TestBuildingRoomBudget(t *testing.T) {
	p := twoFloors(t, planDraft)
	for i := range 2000 {
		f := &p.Floors[i%2]
		x := float64(i / 2)
		f.Backdrop.MetresPerPixel = 10
		f.Rooms = append(f.Rooms, buildingRoom{Key: fmt.Sprintf("r%d", i), Name: "Lab", Kind: "ROOM",
			Polygon: []planPoint{{x, 0}, {x + 1, 0}, {x, 1}}})
	}
	_, _, err := readBuildingDocument(planBytes(t, p), false)
	require.NoError(t, err)
	p.Floors[1].Rooms = append(p.Floors[1].Rooms, buildingRoom{Key: "extra", Name: "Lab", Kind: "ROOM",
		Polygon: []planPoint{{0, 2}, {1, 2}, {0, 3}}})
	_, _, err = readBuildingDocument(planBytes(t, p), false)
	require.ErrorContains(t, err, "too many rooms")
}

func TestBuildingFloorRefusal(t *testing.T) {
	p := twoFloors(t, planWith(squareRoom))
	p.Floors[1].Rooms[0].Polygon = []planPoint{{0, 0}, {1, 1}}
	_, _, err := readBuildingDocument(planBytes(t, p), false)
	var room *RoomRefusal
	require.ErrorAs(t, err, &room)
	require.Equal(t, "upper", room.Extensions()["floor"])
	require.Equal(t, "b", room.Room)
	require.Equal(t, RoomCorners, room.Reason)
}

func TestBuildingV2WriteRefused(t *testing.T) {
	api, ctx, doc := buildingFixture(t)
	b := seedReadyBuilding(t, api, ctx, doc)
	raw := planBytes(t, twoFloors(t, doc))
	const refusal = "writing building plan v2 is disabled"
	_, err := api.CreateBuilding(ctx, "annex", "Annex", string(raw))
	require.EqualError(t, err, refusal)
	_, err = api.SaveBuildingDraft(ctx, "hq", buildingStamp(b), string(raw))
	require.EqualError(t, err, refusal)
	_, err = buildingDraft(api.RDB.DB(ctx), new(twoFloors(t, doc)))
	require.EqualError(t, err, refusal)
	_, err = checkBuildingVersion(api.RDB.DB(ctx), b, raw)
	require.EqualError(t, err, refusal)
	read, err := api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	require.JSONEq(t, string(b.Draft), string(read.Draft))
}
