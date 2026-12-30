// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// raceBehind runs first and, while its transaction holds its locks at the given
// statement, starts second. It returns once both ended, and fails unless second
// waited for first in a statement like waits.
func raceBehind(t *testing.T, f *pgFixture, hook func(func(*gorm.DB)) error, table, waits string, first, second func() error) (error, error) {
	t.Helper()
	was := unitWaitLimit
	t.Cleanup(func() { unitWaitLimit = was })
	unitWaitLimit = "20s"
	sys := f.mgr.Database.WithContext(core.WithSystemContext(f.ctx))
	done := make(chan error, 1)
	started := false
	require.NoError(t, hook(func(tx *gorm.DB) {
		if started || tx.Statement.Table != table || tx.Error != nil {
			return
		}
		started = true
		writer := backendPID(t, tx)
		go func() { done <- second() }()
		waitForRowWaiter(t, sys, done, "the second writer", writer, waits)
	}))
	err := first()
	require.True(t, started, "the first writer never reached %s", table)
	return err, <-done
}

func TestBuildingPublishRacesPostgres(t *testing.T) {
	const buildingLock = "%buildings%FOR UPDATE%"
	setup := func(t *testing.T) (*pgFixture, PlacementEdit, PlacementPoint, func() error) {
		f, edit, point := placementPgFixture(t)
		b, err := f.api.BuildingByToken(f.ctx, "hq")
		require.NoError(t, err)
		return f, edit, point, func() error {
			_, err := f.api.PublishBuilding(f.ctx, "hq", buildingStamp(b), 0, "editor")
			return err
		}
	}
	onUpdate := func(t *testing.T, f *pgFixture) func(func(*gorm.DB)) error {
		cb := f.mgr.Database.Callback().Update()
		t.Cleanup(func() { _ = cb.Remove("test:race") })
		return func(fn func(*gorm.DB)) error { return cb.After("gorm:update").Register("test:race", fn) }
	}
	versions := func(t *testing.T, f *pgFixture, want int) {
		var n int64
		require.NoError(t, f.api.RDB.DB(f.ctx).Model(&BuildingVersion{}).Count(&n).Error)
		require.EqualValues(t, want, n)
	}

	t.Run("two publishers", func(t *testing.T) {
		f, _, _, publish := setup(t)
		first, second := raceBehind(t, f, onUpdate(t, f), "buildings", buildingLock, publish, publish)
		require.NoError(t, first)
		require.ErrorIs(t, second, ErrBuildingConflict)
		versions(t, f, 2)
	})
	// The device was meant for the version that is no longer live.
	t.Run("publish before placement", func(t *testing.T) {
		f, edit, point, publish := setup(t)
		first, second := raceBehind(t, f, onUpdate(t, f), "buildings", buildingLock, publish, func() error {
			_, err := f.api.PlaceDevice(f.ctx, edit, point)
			return err
		})
		require.NoError(t, first)
		require.ErrorIs(t, second, ErrBuildingConflict)
		versions(t, f, 2)
		require.Zero(t, f.count(&Placement{}))
	})
	// The publisher has not seen the device that was placed meanwhile.
	t.Run("placement before publish", func(t *testing.T) {
		f, edit, point, publish := setup(t)
		first, second := raceBehind(t, f, onUpdate(t, f), "buildings", buildingLock, func() error {
			_, err := f.api.PlaceDevice(f.ctx, edit, point)
			return err
		}, publish)
		require.NoError(t, first)
		require.ErrorIs(t, second, ErrBuildingConflict)
		versions(t, f, 1)
		require.EqualValues(t, 1, f.count(&Placement{}))
	})
	t.Run("publish before area deletion", func(t *testing.T) {
		f, _, _, publish := setup(t)
		first, second := raceBehind(t, f, onUpdate(t, f), "buildings", "%areas%FOR UPDATE%", publish, func() error {
			_, err := f.api.DeleteArea(f.ctx, "west")
			return err
		})
		require.NoError(t, first)
		require.ErrorIs(t, second, ErrEntityInUse)
		versions(t, f, 2)
	})
	// The deletion holds the area while it looks for its uses. A room of the published
	// plan is one, so it gives up, and the publisher that waited finds the area still there.
	t.Run("area deletion before publish", func(t *testing.T) {
		f, _, _, publish := setup(t)
		cb := f.mgr.Database.Callback().Query()
		t.Cleanup(func() { _ = cb.Remove("test:race") })
		first, second := raceBehind(t, f, func(fn func(*gorm.DB)) error {
			return cb.After("gorm:query").Register("test:race", fn)
		}, "building_spaces", "%areas%FOR SHARE%", func() error {
			_, err := f.api.DeleteArea(f.ctx, "west")
			return err
		}, publish)
		require.ErrorIs(t, first, ErrEntityInUse)
		require.NoError(t, second)
		versions(t, f, 2)
	})
}
