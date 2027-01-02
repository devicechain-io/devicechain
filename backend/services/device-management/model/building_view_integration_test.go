// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func postgresView(t *testing.T) viewFixture {
	t.Helper()
	f := newPgFixture(t)
	b := seedReadyBuilding(t, f.api, f.ctx, buildingDocumentForTest(t, f.api, f.ctx))
	return seedView(t, f.api, f.ctx, b)
}

func TestBuildingViewPostgres(t *testing.T) {
	f := postgresView(t)
	checkViewScope(t, f)
	checkViewGroup(t, f)
	checkViewTenant(t, f)
	checkRecycledArea(t, f)
}

func TestBuildingViewMoveAndPublishPostgres(t *testing.T) {
	pg := newPgFixture(t)
	b := seedReadyBuilding(t, pg.api, pg.ctx, buildingDocumentForTest(t, pg.api, pg.ctx))
	// Seeding stores two floors in b; the next plan starts from the one-floor draft.
	original := string(b.Draft)
	f := seedView(t, pg.api, pg.ctx, b)
	ctx := f.db.Statement.Context
	require.Len(t, f.read(t, f.member).Rooms[0].Devices, 1)
	edit := PlacementEdit{Target: PlacementRevision{BuildingId: f.b.ID, Version: 1},
		DeviceId: f.owner.SourceId, DeviceToken: "mine", UpdatedBy: "editor"}
	epoch, err := f.api.PlaceDevice(ctx, edit, PlacementPoint{FloorKey: "g", SpaceKey: "a", XMm: 2000, YMm: 2000})
	require.NoError(t, err)
	require.Empty(t, f.read(t, f.member).Rooms[0].Devices, "pin moved to an unlinked room")

	plan := twoFloors(t, original)
	plan.Floors[1].Rooms[0].Area = nil
	stamp := storePlan(t, f.api, ctx, f.b, plan)
	_, err = f.api.PublishBuilding(ctx, f.b.Token, stamp, epoch, "editor")
	require.NoError(t, err)
	got := f.read(t, f.member)
	require.Len(t, got.Rooms, 1)
	require.Equal(t, "a", got.Rooms[0].Key)
	require.Len(t, got.Rooms[0].Devices, 1)
	require.Equal(t, "mine", got.Rooms[0].Devices[0].Token)
}

// Commit a reassignment on another connection between the room and pin
// statements. The first response must be wholly old, the next wholly new.
func TestBuildingViewSnapshotPostgres(t *testing.T) {
	f := postgresView(t)
	changed := false
	queries := f.api.RDB.Database.Callback().Query()
	require.NoError(t, queries.After("gorm:query").Register("test:sell", func(tx *gorm.DB) {
		if _, roomRead := tx.Statement.Model.(*Area); roomRead && !changed && !tx.DryRun && tx.Error == nil && tx.RowsAffected > 0 {
			changed = true
			require.NoError(t, f.db.Model(f.owner).Update("target_token", "two").Error)
		}
	}))
	t.Cleanup(func() { _ = queries.Remove("test:sell") })
	require.Len(t, f.read(t, f.member).Rooms[0].Devices, 1)
	require.True(t, changed)
	f.miss(t, f.member, "hq")
}

func TestBuildingDevicesPostgres(t *testing.T) {
	f := seedOverlay(t, postgresView(t))
	checkOverlayCustomers(t, f)
	checkOverlayAccess(t, f)
}

// postgresView runs the full migration chain, including the first room sweep,
// before the old publisher replaces the active rows.
func TestBuildingViewLatePublishPostgres(t *testing.T) {
	checkLatePublish(t, postgresView(t))
}

func TestBuildingDevicesLatePublishPostgres(t *testing.T) {
	checkLatePositions(t, seedOverlay(t, postgresView(t)))
}

// A second pod commits a replacement after the scoped room query but before
// the fallback can fetch the version. Never combine old rights with a new plan.
func TestBuildingViewOverlapSnapshotPostgres(t *testing.T) {
	f := postgresView(t)
	ctx := f.db.Statement.Context
	want := f.read(t, f.member)
	require.NoError(t, f.db.Exec("UPDATE building_spaces SET outline_mm = NULL WHERE building_id = ?", f.b.ID).Error)
	b, err := f.api.BuildingByToken(ctx, f.b.Token)
	require.NoError(t, err)
	next, _, err := readBuildingDocument(b.Draft, true)
	require.NoError(t, err)
	next.Floors[1].Rooms[0].Area = nil
	next.Floors[1].Rooms[0].Polygon = []planPoint{{1, 2}, {4, 2}, {4, 6}, {1, 6}}
	stamp := storePlan(t, f.api, ctx, b, *next)

	published := false
	queries := f.api.RDB.Database.Callback().Query()
	require.NoError(t, queries.After("gorm:query").Register("test:republish", func(tx *gorm.DB) {
		if _, scoped := tx.Statement.Model.(*Area); scoped && !published && !tx.DryRun && tx.RowsAffected > 0 {
			published = true
			_, err := f.api.PublishBuilding(ctx, f.b.Token, stamp, b.PlacementEpoch, "editor")
			require.NoError(t, err)
		}
	}))
	t.Cleanup(func() { _ = queries.Remove("test:republish") })
	require.Equal(t, want, f.read(t, f.member))
	require.True(t, published)
	f.miss(t, f.member, f.b.Token)
}
