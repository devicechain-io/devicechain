// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"strings"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

func placementFixture(t *testing.T) (*Api, context.Context, PlacementEdit, PlacementPoint) {
	t.Helper()
	api, ctx, b := readyBuilding(t)
	_, err := api.PublishBuilding(ctx, "hq", buildingStamp(b), 0, "author")
	require.NoError(t, err)
	d := &Device{}
	d.Token = "meter"
	require.NoError(t, api.RDB.DB(ctx).Create(d).Error)
	edit := PlacementEdit{Target: PlacementRevision{BuildingId: b.ID, Version: 1}, DeviceId: d.ID, DeviceToken: d.Token, UpdatedBy: "editor"}
	return api, ctx, edit, PlacementPoint{FloorKey: "g", SpaceKey: "a", XMm: 3000, YMm: 2000, ZMm: 1000}
}

func TestPlacementEpoch(t *testing.T) {
	api, ctx, edit, point := placementFixture(t)
	epoch, err := api.PlaceDevice(ctx, edit, point)
	require.NoError(t, err)
	require.EqualValues(t, 1, epoch)
	_, err = api.UnplaceDevice(ctx, edit)
	require.ErrorIs(t, err, ErrBuildingConflict)
	edit.Target.Epoch = epoch
	point.XMm++
	epoch, err = api.PlaceDevice(ctx, edit, point)
	require.NoError(t, err)
	require.EqualValues(t, 2, epoch)
	edit.Target.Epoch = epoch
	epoch, err = api.UnplaceDevice(ctx, edit)
	require.NoError(t, err)
	require.EqualValues(t, 3, epoch)
	live, err := api.PublishedBuilding(ctx, "hq")
	require.NoError(t, err)
	require.Empty(t, live.Placements)
	require.Equal(t, epoch, live.Building.PlacementEpoch)
}

func TestPlacementPublishedRoom(t *testing.T) {
	api, ctx, edit, point := placementFixture(t)
	b, err := api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	_, err = api.SaveBuildingDraft(ctx, "hq", buildingStamp(b), strings.Replace(string(b.Draft), `"key":"a"`, `"key":"new"`, 1))
	require.NoError(t, err)
	for _, bad := range []func(*PlacementPoint){
		func(p *PlacementPoint) { p.SpaceKey = "new" },
		func(p *PlacementPoint) { p.FloorKey = "other" },
		func(p *PlacementPoint) { p.XMm = 4001 },
		func(p *PlacementPoint) { p.ZMm = 3001 },
		func(p *PlacementPoint) { p.ZMm = -1 },
	} {
		q := point
		bad(&q)
		_, err = api.PlaceDevice(ctx, edit, q)
		require.Error(t, err)
	}
	stale := edit
	stale.Target.Version = 2
	_, err = api.PlaceDevice(ctx, stale, point)
	require.ErrorIs(t, err, ErrBuildingConflict)
	_, err = api.PlaceDevice(core.WithTenant(ctx, "other"), edit, point)
	require.Error(t, err)
	_, err = api.PlaceDevice(ctx, edit, point)
	require.NoError(t, err)
	live, err := api.PublishedBuilding(ctx, "hq")
	require.NoError(t, err)
	require.Len(t, live.Placements, 1)
	require.Equal(t, point.XMm, *live.Placements[0].XMm)
}

func TestPlacementTokenReuse(t *testing.T) {
	api, ctx, edit, point := placementFixture(t)
	stale := edit
	stale.DeviceId++
	_, err := api.PlaceDevice(ctx, stale, point)
	require.ErrorIs(t, err, ErrBuildingConflict)
	_, err = api.PlaceDevice(ctx, edit, point)
	require.NoError(t, err)
	// Simulate a delete by an old binary that predates the cascade.
	db := api.RDB.DB(ctx)
	require.NoError(t, db.Unscoped().Delete(&Device{}, edit.DeviceId).Error)
	replacement := &Device{}
	replacement.Token = edit.DeviceToken
	require.NoError(t, db.Create(replacement).Error)
	require.NotEqual(t, edit.DeviceId, replacement.ID)
	live, err := api.PublishedBuilding(ctx, "hq")
	require.NoError(t, err)
	require.Empty(t, live.Placements)
	edit.Target.Epoch = 1
	_, err = api.PlaceDevice(ctx, edit, point)
	require.Error(t, err)
}

func TestPlacementDeleteDevice(t *testing.T) {
	t.Setenv("DC_BUILDINGS_PREVIEW", "true")
	api, ctx, edit, point := placementFixture(t)
	_, err := api.PlaceDevice(ctx, edit, point)
	require.NoError(t, err)
	ok, err := api.DeleteDevice(ctx, edit.DeviceToken)
	require.NoError(t, err)
	require.True(t, ok)
	var rows []Placement
	require.NoError(t, api.RDB.DB(ctx).Find(&rows).Error)
	history := placementIntervals(t, api.RDB.DB(ctx), edit.DeviceId)
	require.Len(t, history, 2)
	require.True(t, history[1].Removed)
	require.Equal(t, history[1].ValidFrom, *history[0].ValidTo)
	require.Empty(t, rows)
	b, err := api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	require.EqualValues(t, 2, b.PlacementEpoch)
}

func TestPlacementReconcile(t *testing.T) {
	t.Setenv("DC_BUILDINGS_PREVIEW", "true")
	for name, change := range map[string][2]string{
		"removed": {`"key":"a"`, `"key":"c"`},
		"shrink":  {"[4,0],[4,4]", "[2,0],[2,4]"},
		"lower":   {`"height":3`, `"height":0.5`},
	} {
		t.Run(name, func(t *testing.T) {
			api, ctx, edit, point := placementFixture(t)
			_, err := api.PlaceDevice(ctx, edit, point)
			require.NoError(t, err)
			b, err := api.BuildingByToken(ctx, "hq")
			require.NoError(t, err)
			saved, err := api.SaveBuildingDraft(ctx, "hq", buildingStamp(b), strings.Replace(string(b.Draft), change[0], change[1], 1))
			require.NoError(t, err)
			_, err = api.PublishBuilding(ctx, "hq", buildingStamp(saved), 1, "editor")
			require.NoError(t, err)
			for i := range 2 {
				live, err := api.PublishedBuilding(ctx, "hq")
				require.NoError(t, err)
				require.Len(t, live.Placements, 1)
				p := live.Placements[0]
				history := placementIntervals(t, api.RDB.DB(ctx), edit.DeviceId)
				require.Len(t, history, 2)
				require.Nil(t, history[1].SpaceKey)
				require.False(t, history[1].Removed)
				require.Nil(t, p.SpaceKey)
				require.Nil(t, p.XMm)
				require.Nil(t, p.YMm)
				require.Nil(t, p.ZMm)
				require.EqualValues(t, 2, live.Building.PlacementEpoch)
				if i == 0 {
					restored, err := api.RollbackBuilding(ctx, "hq", 1, buildingStamp(live.Building))
					require.NoError(t, err)
					_, err = api.PublishBuilding(ctx, "hq", buildingStamp(restored), 2, "editor")
					require.NoError(t, err)
				}
			}
		})
	}
}

func TestPlacementConcurrent(t *testing.T) {
	t.Setenv("DC_BUILDINGS_PREVIEW", "true")
	api, ctx, edit, point := placementFixture(t)
	// One SQLite connection serializes the two requests at transaction entry.
	db, err := api.RDB.Database.DB()
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	start := make(chan struct{})
	done := make(chan error, 2)
	for i := range 2 {
		go func(p PlacementPoint) {
			<-start
			_, err := api.PlaceDevice(ctx, edit, p)
			done <- err
		}(PlacementPoint{FloorKey: point.FloorKey, SpaceKey: point.SpaceKey, XMm: int32(i)})
	}
	close(start)
	first, second := <-done, <-done
	if first != nil {
		first, second = second, first
	}
	require.NoError(t, first)
	require.ErrorIs(t, second, ErrBuildingConflict)
	live, err := api.PublishedBuilding(ctx, "hq")
	require.NoError(t, err)
	require.Len(t, live.Placements, 1)
	require.EqualValues(t, 1, live.Building.PlacementEpoch)
	require.Len(t, placementIntervals(t, api.RDB.DB(ctx), edit.DeviceId), 1)
}

func TestPlacementTransfer(t *testing.T) {
	t.Setenv("DC_BUILDINGS_PREVIEW", "true")
	api, ctx, edit, point := placementFixture(t)
	first, err := api.BuildingByToken(ctx, "hq")
	require.NoError(t, err)
	second, err := api.CreateBuilding(ctx, "other", "Other", strings.Replace(string(first.Draft), `"pic"`, `"other-pic"`, 1))
	require.NoError(t, err)
	var pic BuildingPicture
	db := api.RDB.DB(ctx)
	require.NoError(t, db.Where("building_id = ?", first.ID).First(&pic).Error)
	pic.ID, pic.BuildingId, pic.Token = 0, second.ID, "other-pic"
	require.NoError(t, db.Create(&pic).Error)
	_, err = api.PublishBuilding(ctx, "other", buildingStamp(second), 0, "author")
	require.NoError(t, err)
	_, err = api.PlaceDevice(ctx, edit, point)
	require.NoError(t, err)
	from := edit.Target
	edit.Target.BuildingId = second.ID
	_, err = api.PlaceDevice(ctx, edit, point)
	require.ErrorIs(t, err, ErrPlacedElsewhere)
	require.NotErrorIs(t, err, ErrBuildingConflict)
	_, err = api.UnplaceDevice(ctx, edit)
	require.ErrorIs(t, err, ErrBuildingConflict)
	edit.From = &from
	_, err = api.PlaceDevice(ctx, edit, point)
	require.ErrorIs(t, err, ErrBuildingConflict)
	from.Epoch = 1
	_, err = api.PlaceDevice(ctx, edit, point)
	require.NoError(t, err)
	// A delete discovered the first building before the transfer committed.
	before := placementIntervals(t, db, edit.DeviceId)
	require.Len(t, before, 2)
	require.ErrorIs(t, deleteDevicePlacement(db, edit.DeviceId, first.ID), errDevicesBusy)
	require.Equal(t, before, placementIntervals(t, db, edit.DeviceId))
	old, err := api.PublishedBuilding(ctx, "hq")
	require.NoError(t, err)
	require.Empty(t, old.Placements)
	require.EqualValues(t, 2, old.Building.PlacementEpoch)
	live, err := api.PublishedBuilding(ctx, "other")
	require.NoError(t, err)
	require.Len(t, live.Placements, 1)
	require.EqualValues(t, 1, live.Building.PlacementEpoch)
}
