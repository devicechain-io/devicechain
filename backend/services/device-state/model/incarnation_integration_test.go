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
	"gorm.io/gorm/clause"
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

// A writer of the previous release, frozen here as its conflict arms and default-scoped
// fallback reduced to one device, meets a device whose ownership fact arrived before its first
// report. Neither of its paths knows about anything but visible rows, so the fact must leave
// none behind: the locked (presence) path errors when its lock read finds fewer parents than it
// upserted, and the heartbeat path writes readings under a parent nobody can see. The fact is
// left to the orphan sweep, whose answer from the authority restamps the owners.
func TestPreviousReleaseWriterInheritsPendingOwnership(t *testing.T) {
	api := newPostgresProjectionApi(t, "legacywriter")
	ctx := core.WithTenant(t.Context(), "a")
	at := time.Now().UTC().Truncate(time.Second)
	const insert = `INSERT INTO "device-state".device_states AS t
		(tenant_id, device_token, incarnation, active, last_activity_time, scope_anchors, scope_anchors_at)
		VALUES ('a', ?, ?, ?, ?, '{customer:old}', ?)
		ON CONFLICT (tenant_id, device_token) DO UPDATE SET `
	const lock = `updated_at = t.updated_at WHERE 1 = 0 AND t.tenant_id = 'a'`
	const heartbeat = `last_activity_time = excluded.last_activity_time
		WHERE NOT (t.presence_source <> 'ASSERTED' AND NOT t.active AND
		(t.last_activity_time IS NULL OR excluded.last_activity_time >= t.last_activity_time))
		AND (t.incarnation IS NULL OR excluded.incarnation = t.incarnation) AND t.tenant_id = 'a'`
	for _, path := range []string{"heartbeat", "presence"} {
		t.Run(path, func(t *testing.T) {
			_, err := api.ApplyDeviceOwnership(ctx, path, []string{"customer:new"}, at, 23)
			require.NoError(t, err)
			report := at.Add(-time.Minute)
			write := func(id int64) error {
				return api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
					arm, active, activity := lock, false, any(nil)
					if path == "heartbeat" {
						arm, active, activity = heartbeat, true, report
					}
					res := tx.Exec(insert+arm, path, id, active, activity, report)
					if res.Error != nil {
						return res.Error
					}
					// The locked path always reads what it upserted; the heartbeat path falls
					// back to that read only for a row its guard excluded.
					var rows []DeviceState
					if !active || res.RowsAffected == 0 {
						if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
							Where("device_token = ?", path).Find(&rows).Error; err != nil {
							return err
						}
						if !active && len(rows) != 1 {
							return fmt.Errorf("v1.16 lock read found %d of 1 parents", len(rows))
						}
					}
					for _, row := range rows {
						if row.Incarnation.Valid && id < row.Incarnation.Int64 {
							return nil
						}
						var presenceAt any
						if !active {
							presenceAt = report
						}
						if err := tx.Exec(insert+`active = excluded.active, last_activity_time = excluded.last_activity_time,
							presence_time = ?, scope_anchors = ?, scope_anchors_at = ? WHERE t.tenant_id = 'a'`,
							path, id, active, activity, report, presenceAt, row.ScopeAnchors, row.ScopeAnchorsAt).Error; err != nil {
							return err
						}
					}
					return tx.Exec(`INSERT INTO "device-state".latest_measurements
						(tenant_id, device_token, name, value, occurred_time) VALUES ('a', ?, 'temperature', ?, ?)`, path, id, report).Error
				})
			}
			require.NoError(t, write(23), "the v1.16 %s path", path)
			rows := visibleLegacyStates(t, api, ctx, path)
			require.Len(t, rows, 1, "the device is not visible after its v1.16 %s report", path)
			require.Equal(t, eventIncarnation(23), rows[0].Incarnation)
			require.Equal(t, path == "heartbeat", rows[0].LastActivityTime.Valid)
			require.Equal(t, path == "presence", rows[0].PresenceTime.Valid)
			var all int64
			require.NoError(t, api.RDB.DB(ctx).Unscoped().Model(&DeviceState{}).Where("device_token = ?", path).Count(&all).Error)
			require.EqualValues(t, 1, all, "a hidden row shares the device's key")
			var readings []LatestMeasurement
			require.NoError(t, api.RDB.DB(ctx).Where("device_token = ?", path).Find(&readings).Error)
			require.Len(t, readings, 1)
			require.Equal(t, float64(23), readings[0].Value.Float64)

			// The orphan sweep's answer from the authority stamps the fact's owners.
			_, _, err = api.ReconcileDeviceStateAndOwners(ctx, rows[0], 23, at.Add(-time.Hour),
				Owners{Anchors: []string{"customer:new"}, At: at})
			require.NoError(t, err)
			rows = visibleLegacyStates(t, api, ctx, path)
			require.Len(t, rows, 1)
			require.Equal(t, ownerSet([]string{"customer:new"}), rows[0].ScopeAnchors)
		})
	}
}

func visibleLegacyStates(t *testing.T, api *Api, ctx context.Context, token string) []DeviceState {
	t.Helper()
	var rows []DeviceState
	require.NoError(t, api.RDB.DB(ctx).Where("device_token = ?", token).Find(&rows).Error)
	return rows
}
