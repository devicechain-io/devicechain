// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/geo"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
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
	_, saved, err := decodeBuildingPlan(t.Context(), doc, false)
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

func TestBuildingInputBudget(t *testing.T) {
	raw := []byte(planWith(squareRoom))
	raw = append(raw, strings.Repeat(" ", 1<<20-len(raw))...)
	_, _, err := decodeBuildingPlan(t.Context(), raw, false)
	require.NoError(t, err)
	_, _, err = decodeBuildingPlan(t.Context(), append(raw, ' '), false)
	require.Error(t, err)
}

// A compact plan just under 1 MiB crosses the limit with jsonb's spaces
// after commas and colons. Use disjoint rooms within the same backdrop.
func largeBuildingDraft(t *testing.T, doc string) []byte {
	t.Helper()
	var p buildingPlan
	require.NoError(t, json.Unmarshal([]byte(doc), &p))
	f := &p.Floors[0]
	f.Backdrop.MetresPerPixel = 1
	f.Rooms = nil
	for i := range 2000 {
		x, y := float64(i%50)+0.125, float64(i/50)+0.125
		f.Rooms = append(f.Rooms, buildingRoom{
			Key: fmt.Sprintf("r%d", i), Name: strings.Repeat("界", 128), Kind: "ROOM",
			Polygon: []planPoint{{x, y}, {x + 0.5, y}, {x + 0.5, y + 0.5}, {x + 0.25, y + 0.75}, {x, y + 0.5}},
		})
	}
	raw := planBytes(t, p)
	require.Less(t, len(raw), 1<<20)
	return raw
}

func TestBuildingStoredSpacing(t *testing.T) {
	api, ctx, b := readyBuilding(t)
	original := string(b.Draft)
	raw := largeBuildingDraft(t, original)
	_, compact, err := decodeBuildingPlan(t.Context(), raw, false)
	require.NoError(t, err)
	spaced := strings.NewReplacer(",", ", ", ":", ": ").Replace(string(compact))
	require.Greater(t, len(spaced), 1<<20)
	require.NoError(t, api.RDB.DB(ctx).Model(b).Update("draft", datatypes.JSON(spaced)).Error)
	stored, err := api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	require.Greater(t, len(stored.Draft), 1<<20)
	_, again, err := readBuildingDocument(stored.Draft, true)
	require.NoError(t, err)
	require.Equal(t, compact, again)

	_, err = api.PublishBuilding(ctx, "hq", buildingStamp(stored), 0, "author")
	require.NoError(t, err)
	live, err := api.PublishedBuilding(ctx, "hq")
	require.NoError(t, err)
	_, err = live.Floor()
	require.NoError(t, err)
	saved, err := api.SaveBuildingDraft(ctx, "hq", buildingStamp(live.Building), original)
	require.NoError(t, err)
	_, err = api.RollbackBuilding(ctx, "hq", 1, buildingStamp(saved))
	require.NoError(t, err)
}

func TestBuildingElevationBounds(t *testing.T) {
	const limit = geo.MaxBoxDistanceM
	p := twoFloors(t, planDraft)
	f := &p.Floors[1]
	f.Height = 3
	for _, tc := range []struct {
		order int
		z     float64
		valid bool
	}{
		{-1, -limit, true},
		{-1, -limit - 0.001, false},
		{-1, -1e308, false},
		{1, limit - 3, true},
		{1, limit - 2.999, false},
		{1, limit + 0.001, false},
		{1, 1e308, false},
	} {
		f.Order, f.Z = tc.order, tc.z
		_, _, err := readBuildingDocument(planBytes(t, p), false)
		if tc.valid {
			require.NoError(t, err)
		} else {
			require.ErrorContains(t, err, "upper", "z=%g", tc.z)
		}
	}
}

func TestBuildingV1GroundBeforeRoom(t *testing.T) {
	raw := planWith(secondRoom("[[0,0],[1,1]]"))
	_, _, err := decodeBuildingPlan(t.Context(), []byte(raw), false)
	var room *RoomRefusal
	require.ErrorAs(t, err, &room)
	invalid := strings.Replace(raw, `"order":0`, `"order":1`, 1)
	_, _, err = decodeBuildingPlan(t.Context(), []byte(invalid), false)
	require.ErrorContains(t, err, "one floor at order 0 and elevation 0")
	require.NotErrorAs(t, err, &room)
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
	t.Setenv("DC_BUILDINGS_PREVIEW", "true")
	t.Setenv("DC_BUILDINGS_V2_WRITES", "")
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
	read, err := api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	require.JSONEq(t, string(b.Draft), string(read.Draft))
}

func TestBuildingV2NeedsPreview(t *testing.T) {
	t.Setenv("DC_BUILDINGS_PREVIEW", "false")
	t.Setenv("DC_BUILDINGS_V2_WRITES", "true")
	api, ctx, doc := buildingFixture(t)
	_, err := api.CreateBuilding(ctx, "hq", "HQ", string(planBytes(t, twoFloors(t, doc))))
	require.EqualError(t, err, "writing building plan v2 is disabled")
}

func TestBuildingV2PublishDisabled(t *testing.T) {
	api, ctx, b := readyBuilding(t)
	stamp := storePlan(t, api, ctx, b, twoFloors(t, string(b.Draft)))
	t.Setenv("DC_BUILDINGS_V2_WRITES", "false")
	_, err := api.PublishBuilding(ctx, "hq", stamp, 0, "author")
	require.EqualError(t, err, "writing building plan v2 is disabled")
}

func TestBuildingV2RollbackDisabled(t *testing.T) {
	api, ctx, edit, _ := floorFixture(t)
	b, err := api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	t.Setenv("DC_BUILDINGS_V2_WRITES", "false")
	live, err := api.PublishedBuilding(ctx, "hq")
	require.NoError(t, err)
	require.Len(t, live.Rooms, 2)
	_, err = api.RollbackBuilding(ctx, "hq", 2, buildingStamp(b))
	require.EqualError(t, err, "writing building plan v2 is disabled")
	saved, err := api.RollbackBuilding(ctx, "hq", 1, buildingStamp(b))
	require.NoError(t, err)
	_, err = api.PublishBuilding(ctx, "hq", buildingStamp(saved), edit.Target.Epoch, "editor")
	require.NoError(t, err)
}

func TestBuildingGroundKeyOnUpgrade(t *testing.T) {
	enableBuildingV2(t)
	api, ctx, b := readyBuilding(t)
	p := twoFloors(t, string(b.Draft))
	p.Floors[0].Key = "replacement"
	p.Floors[1].Key = "g"
	_, err := api.SaveBuildingDraft(ctx, "hq", buildingStamp(b), string(planBytes(t, p)))
	require.ErrorContains(t, err, "ground floor key")
	p.Floors[0].Key, p.Floors[1].Key = "g", "upper"
	p.Floors[0], p.Floors[1] = p.Floors[1], p.Floors[0]
	_, err = api.SaveBuildingDraft(ctx, "hq", buildingStamp(b), string(planBytes(t, p)))
	require.NoError(t, err)
}

func TestBuildingDowngrade(t *testing.T) {
	enableBuildingV2(t)
	api, ctx, doc := buildingFixture(t)
	p := twoFloors(t, doc)
	b := seedReadyBuilding(t, api, ctx, string(planBytes(t, p)))
	p.SchemaVersion = 1
	for _, floors := range [][]planFloor{p.Floors, p.Floors[1:], p.Floors[:1]} {
		bad := p
		bad.Floors = append([]planFloor{}, floors...)
		if len(floors) == 1 && floors[0].Order == 0 {
			bad.Floors[0].Z = 1
		}
		_, err := api.SaveBuildingDraft(ctx, "hq", buildingStamp(b), string(planBytes(t, bad)))
		require.ErrorContains(t, err, "elevation 0")
	}
	saved, err := api.SaveBuildingDraft(ctx, "hq", buildingStamp(b), doc)
	require.NoError(t, err)
	v, err := api.PublishBuilding(ctx, "hq", buildingStamp(saved), 0, "editor")
	require.NoError(t, err)
	require.Equal(t, string(saved.Draft), string(v.Document))
}

func TestBuildingWriteOrderBounds(t *testing.T) {
	enableBuildingV2(t)
	api, ctx, doc := buildingFixture(t)
	p := twoFloors(t, doc)
	for _, order := range []int64{2147483647, -2147483648, 2147483648, -2147483649} {
		p.Floors[1].Order, p.Floors[1].Z = int(order), 3
		if order < 0 {
			p.Floors[1].Z = -4
		}
		_, err := api.CreateBuilding(ctx, fmt.Sprintf("site%d", order), "HQ", string(planBytes(t, p)))
		if order == int64(int32(order)) {
			require.NoError(t, err)
		} else {
			require.ErrorContains(t, err, "floor order")
		}
	}
}
