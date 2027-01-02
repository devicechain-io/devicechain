// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func placementIntervals(t *testing.T, db *gorm.DB, device uint) []PlacementInterval {
	t.Helper()
	var rows []PlacementInterval
	require.NoError(t, db.Where("device_id = ?", device).Order("id").Find(&rows).Error)
	return rows
}

func TestPlacementAtomic(t *testing.T) {
	t.Setenv("DC_BUILDINGS_PREVIEW", "true")
	api, ctx, edit, point := placementFixture(t)
	db := api.RDB.DB(ctx)
	var writer gorm.ConnPool
	creates := db.Callback().Create()
	require.NoError(t, creates.Before("gorm:create").Register("test:pin_tx", func(tx *gorm.DB) {
		switch tx.Statement.Table {
		case "placements":
			writer = tx.Statement.ConnPool
		case "building_placement_history":
			require.Same(t, writer, tx.Statement.ConnPool, "pin and history must share a transaction")
		}
	}))
	// Abort after both writes. An independent commit would survive this.
	require.NoError(t, db.Exec(`CREATE TRIGGER reject_epoch BEFORE UPDATE OF placement_epoch ON buildings
		BEGIN SELECT RAISE(ABORT,'epoch refused'); END`).Error)
	_, err := api.PlaceDevice(ctx, edit, point)
	require.NoError(t, creates.Remove("test:pin_tx"))
	require.ErrorContains(t, err, "epoch refused")
	require.Empty(t, placementIntervals(t, db, edit.DeviceId))
	require.NoError(t, db.Exec("DROP TRIGGER reject_epoch").Error)
	_, err = api.PlaceDevice(ctx, edit, point)
	require.NoError(t, err)
	rows := placementIntervals(t, db, edit.DeviceId)
	require.Len(t, rows, 1)
	require.Equal(t, edit.UpdatedBy, rows[0].Actor)
	require.Equal(t, point.XMm, *rows[0].XMm)
	require.NoError(t, db.Exec(`CREATE TRIGGER reject_history BEFORE INSERT ON building_placement_history
		BEGIN SELECT RAISE(ABORT,'history refused'); END`).Error)
	edit.Target.Epoch = 1
	point.XMm++
	_, err = api.PlaceDevice(ctx, edit, point)
	require.ErrorContains(t, err, "history refused")
	require.Equal(t, rows, placementIntervals(t, db, edit.DeviceId))
	var pin Placement
	require.NoError(t, db.First(&pin).Error)
	require.Equal(t, point.XMm-1, *pin.XMm)
}

func TestPlacementWriterGap(t *testing.T) {
	t.Setenv("DC_BUILDINGS_PREVIEW", "true")
	api, ctx, edit, point := placementFixture(t)
	db := api.RDB.DB(ctx)
	_, err := api.PlaceDevice(ctx, edit, point)
	require.NoError(t, err)
	read := func(at time.Time) map[uint]*PlacementInterval {
		result, err := api.BuildingPlacementsAt(ctx, edit.Target.BuildingId, at, []uint{edit.DeviceId})
		require.NoError(t, err)
		return result
	}
	first := placementIntervals(t, db, edit.DeviceId)[0]
	readBefore := first.ValidFrom.Add(-time.Second)
	require.Empty(t, read(readBefore))
	require.Equal(t, point.XMm, *read(first.ValidFrom)[edit.DeviceId].XMm)
	// Legacy SQL can change the point twice and leave the same pin.
	for _, x := range []int32{point.XMm + 1, point.XMm} {
		require.NoError(t, db.Model(&Placement{}).Where("device_id = ?", edit.DeviceId).Update("x_mm", x).Error)
	}
	// Just past the stored end: SQLite rounds it to a millisecond and compares it as text.
	gap := placementIntervals(t, db, edit.DeviceId)[0].ValidTo.Add(time.Microsecond)
	require.Empty(t, read(gap))
	edit.Target.Epoch = 1
	point.XMm++
	_, err = api.PlaceDevice(ctx, edit, point)
	require.NoError(t, err)
	require.Empty(t, read(gap))
	require.Empty(t, read(readBefore))
	rows := placementIntervals(t, db, edit.DeviceId)
	require.Len(t, rows, 2)
	require.Equal(t, point.XMm, *read(rows[1].ValidFrom)[edit.DeviceId].XMm)
	edit.Target.Epoch++
	_, err = api.UnplaceDevice(ctx, edit)
	require.NoError(t, err)
	rows = placementIntervals(t, db, edit.DeviceId)
	require.Len(t, rows, 3)
	require.Equal(t, rows[2].ValidFrom, *rows[1].ValidTo)
	require.Contains(t, read(rows[2].ValidFrom), edit.DeviceId)
	require.Nil(t, read(rows[2].ValidFrom)[edit.DeviceId])
}

func TestPlacementRetention(t *testing.T) {
	api, ctx, edit, _ := placementFixture(t)
	db := api.RDB.DB(ctx)
	edge := time.Now().UTC().Add(-400 * 24 * time.Hour)
	for i, end := range []time.Time{edge.Add(-time.Minute), edge.Add(time.Minute), {}} {
		row := PlacementInterval{DeviceId: edit.DeviceId, ValidFrom: edge.Add(-time.Hour), ValidTo: &end}
		if i == 2 {
			row.ValidTo = nil
		}
		require.NoError(t, db.Create(&row).Error)
	}
	require.NoError(t, api.PrunePlacementHistory(context.Background()))
	rows := placementIntervals(t, db, edit.DeviceId)
	require.Len(t, rows, 2)
	require.Equal(t, edge.Add(time.Minute), *rows[0].ValidTo)
	require.Nil(t, rows[1].ValidTo)
	require.Empty(t, placementIntervals(t, api.RDB.DB(core.WithTenant(ctx, "other")), edit.DeviceId))
}

func TestPlacementPurge(t *testing.T) {
	t.Setenv("DC_BUILDINGS_PREVIEW", "true")
	api, ctx, edit, point := placementFixture(t)
	db := api.RDB.DB(ctx)
	_, err := api.PlaceDevice(ctx, edit, point)
	require.NoError(t, err)
	first := placementIntervals(t, db, edit.DeviceId)[0]
	tenant, _ := core.TenantFromContext(ctx)
	sys := api.RDB.DB(core.WithSystemContext(ctx))
	end := time.Now().UTC()
	fence := rdb.PurgedTenant{Token: tenant, Epoch: first.ValidFrom, PlantedAt: end, CompletedAt: &end}
	require.NoError(t, sys.Create(&fence).Error)
	// Surviving evidence from a partial restore cannot name the successor.
	read, err := api.BuildingPlacementsAt(ctx, edit.Target.BuildingId, first.ValidFrom, []uint{edit.DeviceId})
	require.NoError(t, err)
	require.Empty(t, read)
	require.NoError(t, db.Where("tenant_id = ?", tenant).Delete(&PlacementInterval{}).Error)
	require.Empty(t, placementIntervals(t, db, edit.DeviceId))
}

func TestPlacementDeleteDraft(t *testing.T) {
	t.Setenv("DC_BUILDINGS_PREVIEW", "true")
	api, ctx, b := readyBuilding(t)
	db := api.RDB.DB(ctx)
	// A draft may have residual pins after a restore.
	pin := Placement{BuildingId: b.ID, DeviceId: 1, DeviceToken: "meter", FloorKey: "g"}
	require.NoError(t, db.Create(&pin).Error)
	ok, err := api.DeleteBuilding(ctx, b.Token, buildingStamp(b))
	require.NoError(t, err)
	require.True(t, ok)
	rows := placementIntervals(t, db, pin.DeviceId)
	require.Len(t, rows, 1)
	require.True(t, rows[0].Removed)
	require.Equal(t, b.ID, rows[0].BuildingId)
}
