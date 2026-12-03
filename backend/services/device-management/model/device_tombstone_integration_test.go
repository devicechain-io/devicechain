// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestDeviceTombstonePostgresDeleteAndTokenReuse(t *testing.T) {
	api := NewApi(newPostgresRdbManager(t))
	tenant := "capture-" + uuid.NewString()
	ctx := core.WithTenant(context.Background(), tenant)
	system := core.WithSystemContext(context.Background())
	plan, err := tenantpurge.Classify(system, api.RDB.Database)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := tenantpurge.Sweep(system, api.RDB.Database, plan, tenant, time.Now(), nil)
		require.NoError(t, err)
	})

	dtype := &DeviceType{}
	dtype.Token = "sensor"
	require.NoError(t, api.RDB.DB(ctx).Create(dtype).Error)
	request := &DeviceCreateRequest{Token: "reusable", DeviceTypeToken: dtype.Token}
	before, err := api.CreateDevice(ctx, request)
	require.NoError(t, err)
	deleted, err := api.DeleteDevice(ctx, before.Token)
	require.NoError(t, err)
	require.True(t, deleted)
	after, err := api.CreateDevice(ctx, request)
	require.NoError(t, err)
	require.NotEqual(t, before.ID, after.ID)
	var row DeviceTombstone
	require.NoError(t, api.RDB.DB(ctx).First(&row, before.ID).Error)
	require.Equal(t, tenant, row.TenantId)
	require.Equal(t, before.Token, row.DeviceToken)

	match, err := api.HasDeviceDeletionSince(ctx, before.Token, row.DeletedAt)
	require.NoError(t, err)
	require.True(t, match)
	match, err = api.HasDeviceDeletionSince(ctx, before.Token, row.DeletedAt.Add(time.Microsecond))
	require.NoError(t, err)
	require.False(t, match)
	other := core.WithTenant(context.Background(), "other-"+tenant)
	match, err = api.HasDeviceDeletionSince(other, before.Token, row.DeletedAt)
	require.NoError(t, err)
	require.False(t, match)
}
