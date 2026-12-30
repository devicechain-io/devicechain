// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"encoding/json"
	"testing"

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

func TestBuildingGroundByOrder(t *testing.T) {
	p := twoFloors(t, planWith(squareRoom))
	p.Floors[1].Order, p.Floors[1].Z = -1, -4
	p.Floors[0], p.Floors[1] = p.Floors[1], p.Floors[0]
	live := PublishedBuildingPlan{Version: BuildingVersion{Document: planBytes(t, p)}}
	f, err := live.Floor()
	require.NoError(t, err)
	require.Equal(t, "g", f.Key)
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
