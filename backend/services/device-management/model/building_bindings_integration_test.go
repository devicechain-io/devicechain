// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"fmt"
	"testing"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func bindingPostgres(t *testing.T) (*pgFixture, *Building) {
	t.Helper()
	enableBuildingV3(t)
	was := unitWaitLimit
	t.Cleanup(func() { unitWaitLimit = was })
	unitWaitLimit = "20s"
	f := newPgFixture(t)
	f.ctx = auth.WithClaims(f.ctx, &auth.Claims{Authorities: []string{string(auth.LocationInstalledRead)}})
	f.api.SessionKicker = nil
	create := func(token string) string {
		d, err := f.api.CreateDevice(f.ctx, &DeviceCreateRequest{Token: token, DeviceTypeToken: "dt-a"})
		require.NoError(t, err)
		return fmt.Sprint(d.ID)
	}
	doc := bindingDoc(buildingDocumentForTest(t, f.api, f.ctx), create("motor"), create("meter"))
	return f, seedReadyBuilding(t, f.api, f.ctx, doc)
}

func TestBindingDeleteFirstPostgres(t *testing.T) {
	f, b := bindingPostgres(t)
	sys := f.mgr.Database.WithContext(core.WithSystemContext(f.ctx))
	done := make(chan error, 1)
	deletes := f.mgr.Database.Callback().Delete()
	require.NoError(t, deletes.After("gorm:delete").Register("test:binding_delete", func(tx *gorm.DB) {
		if tx.Statement.Table != "devices" || tx.Error != nil {
			return
		}
		go func() {
			_, err := f.api.PublishBuilding(f.ctx, "hq", buildingStamp(b), 0, "author")
			done <- err
		}()
		waitForRowWaiter(t, sys, done, "publish", backendPID(t, tx), "%devices%FOR SHARE%")
	}))
	t.Cleanup(func() { _ = deletes.Remove("test:binding_delete") })
	ok, err := f.api.DeleteDevice(f.ctx, "meter")
	require.NoError(t, err)
	require.True(t, ok)
	requireBadBinding(t, <-done, "line")
	require.Zero(t, f.count(&BuildingVersion{}))
}

func TestBindingPublishFirstPostgres(t *testing.T) {
	f, b := bindingPostgres(t)
	sys := f.mgr.Database.WithContext(core.WithSystemContext(f.ctx))
	done := make(chan error, 1)
	updates := f.mgr.Database.Callback().Update()
	require.NoError(t, updates.After("gorm:update").Register("test:binding_publish", func(tx *gorm.DB) {
		if tx.Statement.Table != "buildings" || tx.Error != nil {
			return
		}
		go func() {
			ok, err := f.api.DeleteDevice(f.ctx, "motor")
			if err == nil && !ok {
				err = gorm.ErrRecordNotFound
			}
			done <- err
		}()
		waitForRowWaiter(t, sys, done, "delete", backendPID(t, tx), "%devices%FOR UPDATE%")
	}))
	t.Cleanup(func() { _ = updates.Remove("test:binding_publish") })
	_, err := f.api.PublishBuilding(f.ctx, "hq", buildingStamp(b), 0, "author")
	require.NoError(t, err)
	require.NoError(t, <-done)
	live, err := f.api.PublishedBuilding(f.ctx, "hq")
	require.NoError(t, err)
	require.NotContains(t, string(live.Version.Document), "motor")
	// Without the right to installed positions the plan still lists both, and its document has neither.
	reader := auth.WithClaims(f.ctx, &auth.Claims{Authorities: []string{string(auth.DeviceRead)}})
	live, err = f.api.PublishedBuilding(reader, "hq")
	require.NoError(t, err)
	require.NotEmpty(t, live.Equipment)
	require.Len(t, live.Pipes, 1)
	for _, e := range live.Equipment {
		require.Nil(t, e.Binding.Device, e.Key)
	}
	require.Equal(t, "meter", live.Pipes[0].Binding.Device.Token)
	require.NotContains(t, string(live.Version.Document), `"base"`)
	require.NotContains(t, string(live.Version.Document), "meter")
}

func TestBindingRollbackReusePostgres(t *testing.T) {
	f, b := bindingPostgres(t)
	v, err := f.api.PublishBuilding(f.ctx, "hq", buildingStamp(b), 0, "author")
	require.NoError(t, err)
	ok, err := f.api.DeleteDevice(f.ctx, "meter")
	require.NoError(t, err)
	require.True(t, ok)
	recreateDeviceAfterTokenQuarantine(t, f.api, f.ctx, &DeviceCreateRequest{Token: "meter", DeviceTypeToken: "dt-a"})
	current, err := f.api.BuildingByToken(f.ctx, "hq")
	require.NoError(t, err)
	saved, err := f.api.RollbackBuilding(f.ctx, "hq", v.Version, buildingStamp(current))
	require.NoError(t, err)
	require.NotContains(t, string(saved.Draft), `"meter"`)
	require.Contains(t, string(saved.Draft), `"motor"`)
}
