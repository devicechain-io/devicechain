// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"errors"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestBuildingStoredSpacingPostgres(t *testing.T) {
	f := newPgFixture(t)
	doc := buildingDocumentForTest(t, f.api, f.ctx)
	b := seedReadyBuilding(t, f.api, f.ctx, string(largeBuildingDraft(t, doc)))
	require.Greater(t, len(b.Draft), 1<<20)
	_, err := f.api.PublishBuilding(f.ctx, "hq", buildingStamp(b), 0, "author")
	require.NoError(t, err)
	current, err := f.api.BuildingByToken(f.ctx, "hq")
	require.NoError(t, err)
	saved, err := f.api.SaveBuildingDraft(f.ctx, "hq", buildingStamp(current), doc)
	require.NoError(t, err)
	_, err = f.api.RollbackBuilding(f.ctx, "hq", 1, buildingStamp(saved))
	require.NoError(t, err)
}

// Hold the real create transaction open after INSERT. Both deletes must
// wait, then see the newly committed reference in a fresh statement.
func TestBuildingCreateAgainstDeletesPostgres(t *testing.T) {
	f := newPgFixture(t)
	doc := buildingDocumentForTest(t, f.api, f.ctx)
	sys := f.mgr.Database.WithContext(core.WithSystemContext(f.ctx))
	creates := f.mgr.Database.Callback().Create()
	var results []chan error
	require.NoError(t, creates.After("gorm:create").Register("test:building_insert", func(tx *gorm.DB) {
		if tx.Statement.Table != "buildings" || tx.Error != nil {
			return
		}
		writer := backendPID(t, tx)
		for table, remove := range map[string]func() (bool, error){
			"local_frames": func() (bool, error) { return f.api.DeleteLocalFrame(f.ctx, "site") },
			"areas":        func() (bool, error) { return f.api.DeleteArea(f.ctx, "west") },
		} {
			done := make(chan error, 1)
			go func() {
				_, err := remove()
				done <- err
			}()
			waitForRowWaiter(t, sys, done, table, writer, "%"+table+"%FOR UPDATE%")
			results = append(results, done)
		}
	}))
	t.Cleanup(func() { _ = creates.Remove("test:building_insert") })
	_, err := f.api.CreateBuilding(f.ctx, "hq", "HQ", doc)
	require.NoError(t, err)
	require.Len(t, results, 2)
	for _, done := range results {
		require.ErrorIs(t, <-done, ErrEntityInUse)
	}
}

// Pause a save before commit. Publish must compare the timestamp after
// waiting for the building row, before it can validate the new draft.
func TestBuildingPublishAgainstSavePostgres(t *testing.T) {
	f := newPgFixture(t)
	doc := buildingDocumentForTest(t, f.api, f.ctx)
	b, err := f.api.CreateBuilding(f.ctx, "hq", "HQ", doc)
	require.NoError(t, err)
	sys := f.mgr.Database.WithContext(core.WithSystemContext(f.ctx))
	updates := f.mgr.Database.Callback().Update()
	done := make(chan error, 1)
	require.NoError(t, updates.After("gorm:update").Register("test:building_save", func(tx *gorm.DB) {
		if tx.Statement.Table != "buildings" || tx.Error != nil {
			return
		}
		writer := backendPID(t, tx)
		go func() {
			_, err := f.api.PublishBuilding(f.ctx, "hq", buildingStamp(b), 0, "editor")
			done <- err
		}()
		waitForRowWaiter(t, sys, done, "publish", writer, "%buildings%FOR UPDATE%")
	}))
	t.Cleanup(func() { _ = updates.Remove("test:building_save") })
	_, err = f.api.SaveBuildingDraft(f.ctx, "hq", buildingStamp(b), doc)
	require.NoError(t, err)
	require.ErrorIs(t, <-done, ErrBuildingConflict)
}

func TestRoomIndexPostgresAbort(t *testing.T) {
	f := newPgFixture(t)
	b := seedReadyBuilding(t, f.api, f.ctx, buildingDocumentForTest(t, f.api, f.ctx))
	_, err := f.api.PublishBuilding(f.ctx, "hq", buildingStamp(b), 0, "author")
	require.NoError(t, err)
	current, err := f.api.BuildingByToken(f.ctx, "hq")
	require.NoError(t, err)
	stamp := storePlan(t, f.api, f.ctx, current, twoFloors(t, string(b.Draft)))
	updates := f.mgr.Database.Callback().Update()
	stop := errors.New("abort before commit")
	require.NoError(t, updates.After("gorm:update").Register("test:index_abort", func(tx *gorm.DB) {
		if tx.Statement.Table == "buildings" && tx.Error == nil {
			var count int64
			require.NoError(t, tx.Session(&gorm.Session{NewDB: true}).Model(&BuildingSpace{}).
				Where("building_id = ? AND version = 2 AND outline_mm IS NOT NULL", b.ID).Count(&count).Error)
			require.EqualValues(t, 2, count)
			live, err := f.api.PublishedBuilding(f.ctx, "hq")
			require.NoError(t, err)
			require.EqualValues(t, 1, live.Version.Version)
			require.Len(t, live.Rooms, 1)
			_ = tx.AddError(stop)
		}
	}))
	t.Cleanup(func() { _ = updates.Remove("test:index_abort") })
	_, err = f.api.PublishBuilding(f.ctx, "hq", stamp, 0, "author")
	require.ErrorIs(t, err, stop)
	var rows []indexedRoom
	require.NoError(t, f.api.RDB.DB(f.ctx).Model(&BuildingSpace{}).Where("building_id = ?", b.ID).Find(&rows).Error)
	require.Len(t, rows, 1)
	require.EqualValues(t, 1, rows[0].Version)
	require.NotEmpty(t, rows[0].OutlineMm)
}
