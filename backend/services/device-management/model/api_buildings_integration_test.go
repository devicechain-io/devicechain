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
