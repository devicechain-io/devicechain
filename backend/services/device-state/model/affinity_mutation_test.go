// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestAffinitySweepRechecksTheOwnerRow(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(t.Context(), "tenant")
	now := time.Unix(36000, 0).UTC()
	_, err := api.MergeDeviceState(ctx, "device", now.Add(-time.Hour), nil, DeviceIdentity{})
	require.NoError(t, err)

	api.SetAffinityMutation(func(ctx context.Context, token string, run func(*gorm.DB) error) error {
		require.Equal(t, "device", token)
		return api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
			if err := tx.Model(&DeviceState{}).Where("device_token = ?", token).
				UpdateColumn("last_activity_time", now).Error; err != nil {
				return err
			}
			return run(tx)
		})
	})
	count, err := api.SweepInactive(ctx, now)
	require.NoError(t, err)
	require.Zero(t, count)
	require.True(t, stateOf(t, api, ctx, "device").Active)
}

func TestAffinitySweepLeavesAnUnownedDeviceForTheOwner(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(t.Context(), "tenant")
	now := time.Unix(36000, 0).UTC()
	_, err := api.MergeDeviceState(ctx, "device", now.Add(-time.Hour), nil, DeviceIdentity{})
	require.NoError(t, err)
	api.SetAffinityMutation(func(context.Context, string, func(*gorm.DB) error) error {
		return ErrAffinityBucketUnowned
	})
	count, err := api.SweepInactive(ctx, now)
	require.NoError(t, err)
	require.Zero(t, count)
	require.True(t, stateOf(t, api, ctx, "device").Active)
}

func TestAffinityNonOwnerCannotApplyAnOwnershipFact(t *testing.T) {
	api := newTestApi(t)
	ctx := core.WithTenant(t.Context(), "tenant")
	now := time.Unix(36000, 0).UTC()
	_, err := api.MergeDeviceState(ctx, "device", now, nil, DeviceIdentity{})
	require.NoError(t, err)
	api.SetAffinityMutation(func(context.Context, string, func(*gorm.DB) error) error {
		return ErrAffinityBucketUnowned
	})
	applied, err := api.ApplyDeviceOwnership(ctx, "device", []string{"customer:owner"}, now, 1)
	require.ErrorIs(t, err, ErrAffinityBucketUnowned)
	require.False(t, applied)
	require.Empty(t, stateOf(t, api, ctx, "device").ScopeAnchors)
}

// The text reconcile pages candidates outside any bucket transaction, so only the owner's
// fenced transaction may delete, and an unowned device's sibling waits for its owner.
func TestAffinityTextReconcileDeletesOnlyThroughTheOwner(t *testing.T) {
	api := newSQLiteProjectionApi(t, "affinity-texts")
	ctx := core.WithTenant(context.Background(), "acme")
	at := time.Now().UTC().Add(-time.Hour)
	require.NoError(t, api.MergeProjectionBatch(context.Background(), []ProjectionUpdate{
		withLongText(deletionUpdate("acme", "gone", at)), withLongText(deletionUpdate("acme", "kept", at))}))
	v110DeleteDevice(t, api, "acme", "gone")
	requireSiblings(t, api, ctx, "gone", 1)

	api.SetAffinityMutation(func(context.Context, string, func(*gorm.DB) error) error {
		return ErrAffinityBucketUnowned
	})
	n, err := api.ReconcileUnreferencedTexts(ctx)
	require.NoError(t, err)
	require.Zero(t, n)
	requireSiblings(t, api, ctx, "gone", 1)

	var owners []string
	api.SetAffinityMutation(func(ctx context.Context, token string, run func(*gorm.DB) error) error {
		tenant, _ := core.TenantFromContext(ctx)
		owners = append(owners, tenant+"/"+token)
		return api.RDB.DB(ctx).Transaction(run)
	})
	n, err = api.ReconcileUnreferencedTexts(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	require.Equal(t, []string{"acme/gone"}, owners)
	requireSiblings(t, api, ctx, "gone", 0)
	requireSiblings(t, api, ctx, "kept", 1)
}
