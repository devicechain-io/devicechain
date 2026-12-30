// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/datatypes"
	"gorm.io/gorm"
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

func TestBuildingUpstairsPicture(t *testing.T) {
	api, ctx, b := readyBuilding(t)
	db := api.RDB.DB(ctx)
	plan := twoFloors(t, string(b.Draft))
	upper := &plan.Floors[1].Backdrop
	upper.PictureToken = "pending"
	p := pictureInput()
	until := time.Now().Add(time.Hour)
	p.BuildingId, p.Token, p.Status, p.LeaseUntil = b.ID, upper.PictureToken, "PENDING", &until
	p.WidthPx, p.HeightPx, p.SizeBytes = 100, 100, 1
	require.NoError(t, db.Create(&p).Error)
	require.ErrorIs(t, lockBuildingPictures(db, b.ID, &plan), ErrBuildingPictureUnavailable)
	upper.PictureToken = "pic"
	upper.WidthPx++
	require.ErrorIs(t, lockBuildingPictures(db, b.ID, &plan), ErrBuildingPictureUnavailable)
}

func TestBuildingReferenceQueries(t *testing.T) {
	api, ctx, b := readyBuilding(t)
	db := api.RDB.DB(ctx)
	plan := twoFloors(t, string(b.Draft))
	plan.Floors[1].Backdrop.PictureToken = "second"
	p := pictureInput()
	p.BuildingId, p.Token, p.Status, p.ObjectRef = b.ID, "second", "READY", new("ref")
	p.WidthPx, p.HeightPx, p.SizeBytes = 100, 100, 1
	require.NoError(t, db.Create(&p).Error)
	for i := 2; i < 60; i++ {
		f := plan.Floors[0]
		f.Key, f.Order, f.Z = fmt.Sprint("level", i), i, float64(i*3)
		f.Rooms = []buildingRoom{}
		plan.Floors = append(plan.Floors, f)
	}
	counter := countQueries(t, api)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, err := checkBuildingVersion(tx, b, b.Draft)
		return err
	}))
	require.Len(t, counter.taken(), 3, "v1 frame, areas and pictures")

	read, _, err := readBuildingDocument(planBytes(t, plan), true)
	require.NoError(t, err)
	counter.reset()
	require.NoError(t, lockBuildingAreas(db, read))
	require.NoError(t, lockBuildingPictures(db, b.ID, read))
	require.Len(t, counter.taken(), 2, "areas and pictures for 60 floors")
}

func TestBuildingUpstairsPictureRetention(t *testing.T) {
	dst, store, db := pictureFixture(t)
	checkUpstairsRetention(t, dst, store, db)
}

func checkUpstairsRetention(t *testing.T, dst *PictureTarget, store *pictureStore, db *gorm.DB) {
	t.Helper()
	b := dst.building
	plan := twoFloors(t, string(b.Draft))
	// A draft that does not read keeps every picture, so the checks below would
	// pass without looking at a floor.
	_, _, err := readBuildingDocument(planBytes(t, plan), false)
	require.NoError(t, err, "the fixture draft has one floor")
	p := pictureInput()
	p.BuildingId, p.Token = b.ID, "upper"
	name := dst.ref(p).String()
	p.ObjectRef = &name
	plan.Floors[1].Backdrop.PictureToken = p.Token
	raw := datatypes.JSON(planBytes(t, plan))
	require.NoError(t, db.Model(b).Update("draft", raw).Error)
	dst.discard(p)
	require.Empty(t, store.deletes, "upstairs draft")

	plan.Floors[1].Backdrop.PictureToken = "other"
	require.NoError(t, db.Model(b).Update("draft", datatypes.JSON(planBytes(t, plan))).Error)
	dst.discard(p)
	require.Len(t, store.deletes, 1, "unreferenced picture")
	require.Contains(t, store.deletes, dst.ref(p))
	store.deletes = nil
	v := BuildingVersion{BuildingId: b.ID, Version: 1, PublishedBy: "editor", Document: raw}
	require.NoError(t, db.Create(&v).Error)
	dst.discard(p)
	require.Empty(t, store.deletes, "upstairs history")
}
