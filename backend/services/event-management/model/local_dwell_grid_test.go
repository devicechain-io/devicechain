// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"encoding/binary"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/entity"
	"github.com/devicechain-io/dc-microservice/eventtype"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func dwellReadFixture(t *testing.T) (*Api, context.Context, DwellQuery) {
	t.Helper()
	api := newReadTestApi(t)
	require.NoError(t, api.RDB.Database.AutoMigrate(&LocationEvent{}, &DeviceTokenHolder{}))
	grid := dwellGrid()
	grid.Band = &DwellBand{MinZ: 1, MaxZ: 3}
	return api, core.WithTenant(t.Context(), "acme"), DwellQuery{
		DeviceTokens: []string{"a", "b"}, Start: dwellStart, End: dwellStart.Add(20 * time.Second), Grid: grid,
	}
}

func storedDwellFix(device string, seconds int) LocationEvent {
	row := dwellFix(time.Duration(seconds)*time.Second, 0, 0, 2)
	row.DeviceToken, row.EventType = device, eventtype.Location
	row.EventId = []byte{device[0], byte(seconds)}
	row.PayloadId = row.EventId
	return row
}

func TestDwellGridKeepsIncompleteFixes(t *testing.T) {
	api, ctx, q := dwellReadFixture(t)
	rows := []LocationEvent{storedDwellFix("a", 20), storedDwellFix("a", 10), storedDwellFix("a", 0)}
	rows[1].Latitude.Valid = false
	require.NoError(t, api.RDB.DB(ctx).Create(&rows).Error)
	res, err := api.LocalDwellGrid(ctx, q)
	require.NoError(t, err)
	require.Equal(t, 20*time.Second, res.Excluded.InvalidFix)
	require.Empty(t, res.Cells)
}

func TestDwellGridTenantTwins(t *testing.T) {
	api, ctx, q := dwellReadFixture(t)
	for tenant, second := range map[string]int{"acme": 10, "other": 20} {
		db := api.RDB.DB(core.WithTenant(context.Background(), tenant))
		require.NoError(t, db.Create(&[]LocationEvent{storedDwellFix("a", 0), storedDwellFix("a", second)}).Error)
	}
	res, err := api.LocalDwellGrid(ctx, q)
	require.NoError(t, err)
	require.Equal(t, 10*time.Second, res.Credited)
}

func TestDwellGridRecreatedToken(t *testing.T) {
	api, ctx, q := dwellReadFixture(t)
	db := api.RDB.DB(ctx)
	cut := dwellStart.Add(30 * time.Second)
	require.NoError(t, db.Create(&EntityDeletionWatermark{EntityType: string(entity.TypeDevice),
		EntityToken: "b", DeletedTime: cut}).Error)
	require.NoError(t, db.Create(&DeviceTokenHolder{DeviceToken: "b", HeldSince: cut}).Error)
	for _, second := range []int{0, 10, 20} {
		fix := storedDwellFix("b", second)
		received := cut
		if second == 0 {
			received = cut.Add(-time.Second)
		}
		require.NoError(t, db.Create(&Event{EventId: fix.EventId, DeviceToken: "b",
			EventType: eventtype.Location, OccurredTime: fix.OccurredTime, ProcessedTime: received}).Error)
		require.NoError(t, db.Create(&fix).Error)
	}
	res, err := api.LocalDwellGrid(ctx, q)
	require.NoError(t, err)
	require.Equal(t, 10*time.Second, res.Credited)
}

func TestDwellGridRefusesOverflowAcrossDevices(t *testing.T) {
	api, ctx, q := dwellReadFixture(t)
	db := api.RDB.DB(ctx)
	require.NoError(t, db.Create(&[]LocationEvent{storedDwellFix("a", 0), storedDwellFix("a", 10)}).Error)
	// Incomplete rows consume the same budget. Exactly 20,000 still fits.
	rows := make([]LocationEvent, 19998)
	for i := range rows {
		rows[i] = storedDwellFix("b", 0)
		rows[i].PayloadId = binary.BigEndian.AppendUint32(nil, uint32(i))
		rows[i].Elevation.Valid = false
	}
	require.NoError(t, db.CreateInBatches(&rows, 500).Error)
	res, err := api.LocalDwellGrid(ctx, q)
	require.NoError(t, err)
	require.Equal(t, 10*time.Second, res.Credited)
	last := storedDwellFix("b", 20)
	require.NoError(t, db.Create(&last).Error)
	res, err = api.LocalDwellGrid(ctx, q)
	require.ErrorContains(t, err, "20000")
	require.Nil(t, res)
}

func TestDwellGridSharesOneBoundedTransaction(t *testing.T) {
	api, ctx, q := dwellReadFixture(t)
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var first gorm.ConnPool
	var reads int
	require.NoError(t, api.RDB.Database.Callback().Query().After("gorm:query").Register("test:heat", func(db *gorm.DB) {
		if first == nil {
			first = db.Statement.ConnPool
			require.IsType(t, (*sql.Tx)(nil), first)
		}
		require.Same(t, first, db.Statement.ConnPool)
		_, bounded := db.Statement.Context.Deadline()
		require.True(t, bounded)
		if db.Statement.Table == "location_events" {
			reads++
			if reads == 2 {
				cancel()
			}
		}
	}))
	res, err := api.LocalDwellGrid(ctx, q)
	require.Equal(t, 2, reads)
	require.Error(t, err)
	require.Nil(t, res)
}
