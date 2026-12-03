// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestDeviceDeletionLookupUsesTenantAndInclusiveCutoff(t *testing.T) {
	api := newDeleteEmitTestApi(t)
	owner := core.WithTenant(context.Background(), "acme")
	other := core.WithTenant(context.Background(), "other")
	deletedAt := time.Now().UTC().Truncate(time.Second)
	require.NoError(t, api.RDB.DB(owner).Create(&DeviceTombstone{
		DeviceId: 1, DeviceToken: "dev", DeletedAt: deletedAt,
	}).Error)
	for _, tc := range []struct {
		ctx    context.Context
		cutoff time.Time
		want   bool
	}{
		{owner, deletedAt.Add(-time.Second), true},
		{owner, deletedAt, true},
		{owner, deletedAt.Add(time.Second), false},
		{other, deletedAt.Add(-time.Second), false},
	} {
		match, err := api.HasDeviceDeletionSince(tc.ctx, "dev", tc.cutoff)
		require.NoError(t, err)
		require.Equal(t, tc.want, match, "tenant lookup at %v", tc.cutoff)
	}
}

func TestDeleteDeviceRollsBackIfTombstoneCannotBeWritten(t *testing.T) {
	api := newDeleteEmitTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")
	device := &Device{}
	device.Token = "dev"
	require.NoError(t, api.RDB.DB(ctx).Create(device).Error)

	writeErr := errors.New("tombstone write failed")
	require.NoError(t, api.RDB.Database.Callback().Create().Before("gorm:create").
		Register("test:fail-tombstone", func(tx *gorm.DB) {
			if tx.Statement.Table == "device_tombstones" {
				tx.AddError(writeErr)
			}
		}))
	deleted, err := api.DeleteDevice(ctx, device.Token)
	require.ErrorIs(t, err, writeErr)
	require.False(t, deleted)
	devices, err := api.DevicesByToken(ctx, []string{device.Token})
	require.NoError(t, err)
	require.Len(t, devices, 1)
	require.Equal(t, device.ID, devices[0].ID)
}

func TestDeviceTombstonePruningWaitsForCaptureAndInbound(t *testing.T) {
	api := newDeleteEmitTestApi(t)
	ctx := core.WithTenant(context.Background(), "acme")
	now := time.Now().UTC().Truncate(time.Second)
	old := now.Add(-2 * messaging.StreamMaxAge)
	recent := now.Add(-time.Hour)
	db := api.RDB.DB(ctx)
	for i, deletedAt := range []time.Time{old, recent} {
		require.NoError(t, db.Create(&DeviceTombstone{
			DeviceId: uint(i + 1), DeviceToken: "dev", DeletedAt: deletedAt,
		}).Error)
	}
	read := func(id uint) DeviceTombstone {
		var row DeviceTombstone
		require.NoError(t, db.First(&row, id).Error)
		return row
	}

	require.NoError(t, api.PruneDeviceTombstones(ctx, now, old.Add(-time.Second)))
	require.Nil(t, read(1).PruneAfter, "the age-unbounded store can still deliver an older capture")
	require.Nil(t, read(2).PruneAfter, "ordinary capture can still deliver an older capture")

	require.NoError(t, api.PruneDeviceTombstones(ctx, now, time.Time{}))
	require.Nil(t, read(2).PruneAfter)
	ready := read(1).PruneAfter
	require.NotNil(t, ready)
	require.GreaterOrEqual(t, ready.Sub(now), 2*messaging.StreamMaxAge)
	require.NoError(t, api.PruneDeviceTombstones(ctx, *ready, time.Time{}))
	read(1)
	require.NoError(t, api.PruneDeviceTombstones(ctx, ready.Add(time.Second), time.Time{}))
	var row DeviceTombstone
	require.ErrorIs(t, db.First(&row, 1).Error, gorm.ErrRecordNotFound)
}
