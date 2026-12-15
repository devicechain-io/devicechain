// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/presence"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestOwnershipFactSerializesWithIncarnationReset(t *testing.T) {
	api := newPostgresProjectionApi(t, "ownershipreset")
	replica := newPostgresReplica(t, api)
	ctx, cancel := context.WithTimeout(core.WithTenant(t.Context(), "a"), 20*time.Second)
	defer cancel()
	at := time.Now().UTC().Truncate(time.Second)
	require.NoError(t, api.MergeProjectionEvent(ctx, withIncarnation(withLongText(deletionUpdate("a", "d", at)), 17)))
	replacement := withIncarnation(deletionUpdate("a", "d", at.Add(-time.Minute)), 23)
	replacement.Identity.Owners.Anchors = []string{"customer:replacement"}
	replacement.Measurements[0].Value.Float64 = 23

	// Run the competing merge between the fact's read and update. Bound
	// only the replica's lock wait, so an unrelated timeout cannot pass.
	pool, err := replica.RDB.Database.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	_, err = pool.ExecContext(ctx, "SET lock_timeout = '500ms'")
	require.NoError(t, err)
	var blocked error
	require.NoError(t, api.RDB.Database.Callback().Query().After("gorm:query").Register("test:race_reset", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*DeviceState); ok && blocked == nil {
			blocked = replica.MergeProjectionBatch(ctx, []ProjectionUpdate{replacement})
		}
	}))
	applied, err := api.ApplyDeviceOwnership(ctx, "d", []string{"customer:former"}, at.Add(time.Minute), 17)
	require.NoError(t, err)
	require.True(t, applied)
	require.ErrorContains(t, blocked, "55P03")
	require.NoError(t, replica.MergeProjectionBatch(ctx, []ProjectionUpdate{replacement}))
	row := stateOf(t, replica, ctx, "d")
	require.Equal(t, eventIncarnation(23), row.Incarnation)
	require.Equal(t, ownerSet(replacement.Identity.Owners.Anchors), row.ScopeAnchors)
	requireLiveCounts(t, replica, "a", "d", 1)
	requireSiblings(t, replica, ctx, "d", 0)
	var reading LatestMeasurement
	require.NoError(t, replica.RDB.DB(ctx).First(&reading).Error)
	require.Equal(t, float64(23), reading.Value.Float64)
	for _, owner := range []string{"customer:old-owner", "customer:former"} {
		view := auth.WithClaims(ctx, &auth.Claims{ScopeAnchors: []string{owner}})
		for _, table := range []any{&DeviceState{}, &LatestMeasurement{}, &LatestLocation{}, &DroppedMeasurement{}} {
			var n int64
			require.NoError(t, replica.RDB.DB(view).Model(table).Count(&n).Error)
			require.Zero(t, n, "%s %T", owner, table)
		}
	}
}

func TestReplacementOwnerCannotReadLegacyIncarnationChildrenOnPostgres(t *testing.T) {
	assertLegacyOwnershipIsolated(t, newPostgresProjectionApi(t, "legacyownership"), true)
}

func TestLateDeletedEventNewOwnerSeesOnlyNewIncarnation(t *testing.T) {
	assertLateDeletedEventIsStampedAndReplaced(t, newPostgresProjectionApi(t, "lateincarnation"), true)
}

func TestIncarnationResetAndOrdinaryBatchDoNotDeadlock(t *testing.T) {
	api := newPostgresProjectionApi(t, "incarnation")
	replica := newPostgresReplica(t, api)
	ctx, cancel := context.WithTimeout(core.WithTenant(context.Background(), "a"), 30*time.Second)
	defer cancel()
	for i := 0; i < 20; i++ {
		token, other := fmt.Sprintf("a-%d", i), fmt.Sprintf("b-%d", i)
		at := time.Now().UTC()
		old := withIncarnation(deletionUpdate("a", token, at), 17)
		require.NoError(t, api.MergeProjectionBatch(ctx, []ProjectionUpdate{old}))
		newEvent := withIncarnation(deletionUpdate("a", token, at.Add(-time.Hour)), 23)
		newEvent.Measurements[0].Value.Float64 = 23
		// Exercise both the real heartbeat SQL guard and the locked reset.
		if i%2 != 0 {
			newEvent.Presence = &PresenceTransition{Claim: presence.ClaimConnected, SessionId: 1}
		}
		ordinary := withIncarnation(deletionUpdate("a", other, at), 31)
		start, results := make(chan struct{}), make(chan error, 2)
		go func() { <-start; results <- api.MergeProjectionBatch(ctx, []ProjectionUpdate{newEvent, ordinary}) }()
		go func() { <-start; results <- replica.MergeProjectionBatch(ctx, []ProjectionUpdate{old, ordinary}) }()
		close(start)
		for j := 0; j < 2; j++ {
			select {
			case err := <-results:
				require.NoError(t, err)
			case <-ctx.Done():
				t.Fatal("reset and ordinary batch did not complete")
			}
		}
		var row DeviceState
		require.NoError(t, api.RDB.DB(ctx).Where("device_token = ?", token).First(&row).Error)
		require.Equal(t, eventIncarnation(23), row.Incarnation)
		var reading LatestMeasurement
		require.NoError(t, api.RDB.DB(ctx).Where("device_token = ?", token).First(&reading).Error)
		require.Equal(t, float64(23), reading.Value.Float64)
	}
}
