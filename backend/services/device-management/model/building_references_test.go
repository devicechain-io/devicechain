// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
)

func TestBuildingUpstairsArea(t *testing.T) {
	api, ctx, b := readyBuilding(t)
	db := api.RDB.DB(ctx)
	plan := twoFloors(t, string(b.Draft))
	plan.Floors[0].Rooms[0].Area = nil
	require.NoError(t, db.Model(b).Update("draft", datatypes.JSON(planBytes(t, plan))).Error)
	deleted, err := api.DeleteArea(ctx, "west")
	require.ErrorIs(t, err, ErrEntityInUse)
	require.False(t, deleted)
}

func TestBuildingSavePreservesStoredV2(t *testing.T) {
	t.Setenv("DC_BUILDINGS_V2_WRITES", "false")
	api, ctx, b := readyBuilding(t)
	original := string(b.Draft)
	raw := datatypes.JSON(planBytes(t, twoFloors(t, original)))
	require.NoError(t, api.RDB.DB(ctx).Model(b).Update("draft", raw).Error)
	stored, err := api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	_, err = api.SaveBuildingDraft(ctx, "hq", buildingStamp(stored), string(raw))
	require.EqualError(t, err, "writing building plan v2 is disabled")
	_, err = api.SaveBuildingDraft(ctx, "hq", buildingStamp(stored), original)
	require.ErrorIs(t, err, ErrBuildingConflict)
	after, err := api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	require.JSONEq(t, string(raw), string(after.Draft))
}

func TestBuildingUpstairsAreaIdentity(t *testing.T) {
	api, ctx, doc := buildingFixture(t)
	db := api.RDB.DB(ctx)
	plan := twoFloors(t, doc)
	upper := &plan.Floors[1].Rooms[0]
	upper.Area = &planReference{ID: upper.Area.ID, Token: "east"}
	refused := &RoomRefusal{Floor: plan.Floors[1].Key, Room: upper.Key, Reason: RoomArea}
	require.Equal(t, refused, lockBuildingAreas(db, &plan))
	plan.Floors[0].Rooms[0].Area = nil
	require.Equal(t, refused, lockBuildingAreas(db, &plan))
	upper.Area = &planReference{ID: "4711", Token: "west"}
	require.Equal(t, refused, lockBuildingAreas(db, &plan), "an ID that is gone, though its token is in use again")
}
