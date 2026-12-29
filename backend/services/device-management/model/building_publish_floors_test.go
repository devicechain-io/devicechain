// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/devicechain-io/dc-microservice/geo"
	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
)

func enableBuildingV2(t *testing.T) {
	t.Helper()
	t.Setenv("DC_BUILDINGS_PREVIEW", "true")
	t.Setenv("DC_BUILDINGS_V2_WRITES", "true")
}

func storePlan(t *testing.T, api *Api, ctx context.Context, b *Building, plan buildingPlan) string {
	t.Helper()
	enableBuildingV2(t)
	require.NoError(t, api.RDB.DB(ctx).Model(b).Update("draft", datatypes.JSON(planBytes(t, plan))).Error)
	saved, err := api.BuildingByToken(ctx, b.Token)
	require.NoError(t, err)
	return buildingStamp(saved)
}

func TestBuildingAllRooms(t *testing.T) {
	api, ctx, b := readyBuilding(t)
	plan := twoFloors(t, string(b.Draft))
	stamp := storePlan(t, api, ctx, b, plan)
	counter := countQueries(t, api)
	_, err := api.PublishBuilding(ctx, "hq", stamp, 0, "author")
	require.NoError(t, err)
	require.Len(t, counter.taken(), 7, "building lookup and lock, history, frame, areas, pictures, pins")
	live, err := api.PublishedBuilding(ctx, "hq")
	require.NoError(t, err)
	require.Len(t, live.Rooms, 2)
	require.Equal(t, "g", live.Rooms[0].FloorKey)
	require.Equal(t, "upper", live.Rooms[1].FloorKey)
}

func TestBuildingGroundByOrder(t *testing.T) {
	p := twoFloors(t, planWith(squareRoom))
	p.Floors[1].Order, p.Floors[1].Z = -1, -4
	p.Floors[0], p.Floors[1] = p.Floors[1], p.Floors[0]
	live := PublishedBuildingPlan{Version: BuildingVersion{Document: planBytes(t, p)}}
	f, err := live.Floor()
	require.NoError(t, err)
	require.Equal(t, "g", f.Key)
}

func floorFixture(t *testing.T) (*Api, context.Context, PlacementEdit, buildingPlan) {
	t.Helper()
	api, ctx, edit, _ := placementFixture(t)
	b, err := api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	plan := twoFloors(t, string(b.Draft))
	enableBuildingV2(t)
	saved, err := api.SaveBuildingDraft(ctx, "hq", buildingStamp(b), string(planBytes(t, plan)))
	require.NoError(t, err)
	v, err := api.PublishBuilding(ctx, "hq", buildingStamp(saved), 0, "author")
	require.NoError(t, err)
	edit.Target.Version = v.Version
	edit.Target.Epoch, err = api.BuildingPlacement(ctx, "hq", edit, "b", &geo.Local{X: 3, Y: 2, Z: 1})
	require.NoError(t, err)
	return api, ctx, edit, plan
}

func TestBuildingFloorRollback(t *testing.T) {
	api, ctx, edit, plan := floorFixture(t)
	b, err := api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	saved, err := api.RollbackBuilding(ctx, "hq", 1, buildingStamp(b))
	require.NoError(t, err)
	_, err = api.PublishBuilding(ctx, "hq", buildingStamp(saved), edit.Target.Epoch, "editor")
	require.NoError(t, err)
	live, err := api.PublishedBuilding(ctx, "hq")
	require.NoError(t, err)
	require.Len(t, live.Rooms, 1)
	require.Len(t, live.Placements, 1)
	p := live.Placements[0]
	require.Nil(t, p.SpaceKey)
	require.Nil(t, p.ZMm)
	require.Equal(t, "g", p.FloorKey)
	require.Empty(t, storedInstallation(t, api, ctx, edit.DeviceId))
	require.Equal(t, edit.Target.Epoch+1, live.Building.PlacementEpoch)
	saved, err = api.RollbackBuilding(ctx, "hq", 2, buildingStamp(live.Building))
	require.NoError(t, err)
	require.JSONEq(t, string(planBytes(t, plan)), string(saved.Draft))
	_, err = api.PublishBuilding(ctx, "hq", buildingStamp(saved), live.Building.PlacementEpoch, "editor")
	require.NoError(t, err)
	live, err = api.PublishedBuilding(ctx, "hq")
	require.NoError(t, err)
	require.Len(t, live.Rooms, 2)
	require.Nil(t, live.Placements[0].SpaceKey)
}

func TestBuildingFloorEpoch(t *testing.T) {
	api, ctx, edit, _ := floorFixture(t)
	b, err := api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	_, err = api.PublishBuilding(ctx, "hq", buildingStamp(b), edit.Target.Epoch-1, "editor")
	require.ErrorIs(t, err, ErrBuildingConflict)
	edit.Target.Epoch--
	_, err = api.UnplaceDevice(ctx, edit)
	require.ErrorIs(t, err, ErrBuildingConflict)
}

func TestBuildingFloorElevation(t *testing.T) {
	api, ctx, edit, plan := floorFixture(t)
	check := func(z float64) {
		t.Helper()
		got := storedInstallation(t, api, ctx, edit.DeviceId)
		require.NotNil(t, got.InstalledElev)
		require.InDelta(t, z+1, *got.InstalledElev, 0.0001)
		live, err := api.PublishedBuilding(ctx, "hq")
		require.NoError(t, err)
		p := live.Placements[0]
		require.EqualValues(t, 1000, *p.ZMm)
		require.Equal(t, "upper", p.FloorKey)
		require.Equal(t, got.InstalledUpdatedAt, p.InferredAt)
		edit.Target.Version, edit.Target.Epoch = live.Version.Version, live.Building.PlacementEpoch
	}
	check(3)
	b, err := api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	plan.Floors[1].Z = 5
	_, err = api.PublishBuilding(ctx, "hq", storePlan(t, api, ctx, b, plan), edit.Target.Epoch, "author")
	require.NoError(t, err)
	check(5)
	plan.Floors[1].Order, plan.Floors[1].Z = -1, -4
	b, err = api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	_, err = api.PublishBuilding(ctx, "hq", storePlan(t, api, ctx, b, plan), edit.Target.Epoch, "author")
	require.NoError(t, err)
	check(-4)
	edit.Target.Epoch, err = api.BuildingPlacement(ctx, "hq", edit, "a", &geo.Local{X: 3, Y: 2, Z: 1})
	require.NoError(t, err)
	require.InDelta(t, 1, *storedInstallation(t, api, ctx, edit.DeviceId).InstalledElev, 0.0001)
}

func TestBuildingFloorSurvey(t *testing.T) {
	api, ctx, edit, plan := floorFixture(t)
	source := InstalledSourceSurvey
	want, err := api.SetInstalledPosition(ctx, PositionFamilyDevice, edit.DeviceToken,
		InstalledPositionInput{Latitude: 41, Longitude: -3, Source: &source})
	require.NoError(t, err)
	b, err := api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	plan.Floors[1].Z = 6
	_, err = api.PublishBuilding(ctx, "hq", storePlan(t, api, ctx, b, plan), edit.Target.Epoch, "author")
	require.NoError(t, err)
	require.Equal(t, *want, storedInstallation(t, api, ctx, edit.DeviceId))
	live, err := api.PublishedBuilding(ctx, "hq")
	require.NoError(t, err)
	require.Nil(t, live.Placements[0].InferredAt)
}

type indexedRoom struct {
	Version    int32
	FloorKey   string
	FloorOrder int64
	OriginXMm  int64
	OriginYMm  int64
	OutlineMm  string
}

func TestRoomIndexLocal(t *testing.T) {
	api, ctx, b := readyBuilding(t)
	plan := twoFloors(t, string(b.Draft))
	plan.Floors[1].Rooms[0].Polygon = []planPoint{{5, 4}, {2.125, 3}, {4, 1.25}}
	plan.Floors[0], plan.Floors[1] = plan.Floors[1], plan.Floors[0]
	_, err := api.PublishBuilding(ctx, "hq", storePlan(t, api, ctx, b, plan), 0, "author")
	require.NoError(t, err)
	var rows []indexedRoom
	require.NoError(t, api.RDB.DB(ctx).Model(&BuildingSpace{}).Order("space_key").Find(&rows).Error)
	require.Len(t, rows, 2)
	require.JSONEq(t, "[[0,0],[4000,0],[4000,4000],[0,4000]]", rows[0].OutlineMm)
	require.Equal(t, "upper", rows[1].FloorKey)
	require.EqualValues(t, 1, rows[1].FloorOrder)
	require.EqualValues(t, 2125, rows[1].OriginXMm)
	require.EqualValues(t, 1250, rows[1].OriginYMm)
	require.JSONEq(t, "[[2875,2750],[0,1750],[1875,0]]", rows[1].OutlineMm)
	live, err := api.PublishedBuilding(ctx, "hq")
	require.NoError(t, err)
	raw, err := json.Marshal(live.Rooms)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "2125")
	require.Nil(t, live.Rooms[1].OriginXMm)
	require.Nil(t, live.Rooms[1].OutlineMm)
}

func TestRoomIndexAtomic(t *testing.T) {
	api, ctx, b := readyBuilding(t)
	db := api.RDB.DB(ctx)
	_, err := api.PublishBuilding(ctx, "hq", buildingStamp(b), 0, "author")
	require.NoError(t, err)
	current, err := api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	stamp := storePlan(t, api, ctx, current, twoFloors(t, string(b.Draft)))
	require.NoError(t, db.Exec(`CREATE TRIGGER stop_publish BEFORE UPDATE OF published_version ON buildings
		WHEN EXISTS (SELECT 1 FROM building_spaces WHERE building_id = NEW.id AND version = NEW.published_version
			AND floor_key = 'upper' AND outline_mm IS NOT NULL)
		BEGIN SELECT RAISE(ABORT, 'after upstairs'); END`).Error)
	_, err = api.PublishBuilding(ctx, "hq", stamp, 0, "author")
	require.ErrorContains(t, err, "after upstairs")
	var rows []indexedRoom
	require.NoError(t, db.Model(&BuildingSpace{}).Find(&rows).Error)
	require.Len(t, rows, 1)
	require.EqualValues(t, 1, rows[0].Version)
	require.NotEmpty(t, rows[0].OutlineMm)
}

func TestRoomIndexRollback(t *testing.T) {
	api, ctx, edit, _ := floorFixture(t)
	b, err := api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	restored, err := api.RollbackBuilding(ctx, "hq", 1, buildingStamp(b))
	require.NoError(t, err)
	var rows []indexedRoom
	db := api.RDB.DB(ctx)
	require.NoError(t, db.Model(&BuildingSpace{}).Find(&rows).Error)
	require.Len(t, rows, 2)
	v, err := api.PublishBuilding(ctx, "hq", buildingStamp(restored), edit.Target.Epoch, "editor")
	require.NoError(t, err)
	require.NoError(t, db.Model(&BuildingSpace{}).Find(&rows).Error)
	require.Len(t, rows, 1)
	require.Equal(t, v.Version, rows[0].Version)
	require.Equal(t, "g", rows[0].FloorKey)
	require.NotEmpty(t, rows[0].OutlineMm)
}
