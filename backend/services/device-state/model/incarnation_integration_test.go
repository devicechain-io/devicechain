// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"database/sql"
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

// THE ROLLING UPGRADE. An ownership fact reaches an upgraded pod before the device's first
// report, and a pod of the previous release (v1.17) folds that report. The two writers of
// v1.17, whose statements are v1.16's, are replayed here frozen, reduced to one device:
//
//   - presence: the locked path. Its lockOrCreate upsert takes the device's key (inserting a
//     blank row, or locking the existing one and changing nothing), then reads the row back
//     FOR UPDATE through the default scope and refuses a short read.
//   - heartbeat: the data path. Its upsert inserts the device's row, or updates it unless the
//     guard excludes it; an excluded row is read back through the default scope, with no
//     cardinality check, and the readings are written either way.
//
// Against a pending fact kept as a hidden device_states row (deleted_at = epoch), the
// presence path collides with it, reads 0 of 1 parents and fails its batch (H1), and the
// heartbeat path's guard excludes it, so the report is acknowledged with its reading written
// under a parent nobody can see (H2). Kept in pending_ownerships, the fact is invisible to
// both: each inserts the device's row as it would for any first report, and the upgraded
// orphan sweep then hands the pending stamp to that row.
func TestPreviousReleaseWriterInheritsPendingOwnership(t *testing.T) {
	api := newPostgresProjectionApi(t, "legacywriter")
	ctx := core.WithTenant(t.Context(), "a")
	at := time.Now().UTC().Truncate(time.Second)
	report := at.Add(-time.Minute)
	const upsert = `INSERT INTO "device-state".device_states AS t
		(tenant_id, device_token, incarnation, active, last_activity_time, scope_anchors, scope_anchors_at)
		VALUES ('a', ?, ?, ?, ?, ?, ?)
		ON CONFLICT (tenant_id, device_token) DO UPDATE SET `
	const lockArm = `updated_at = t.updated_at WHERE 1 = 0 AND t.tenant_id = 'a'`
	const heartbeatArm = `last_activity_time = excluded.last_activity_time
		WHERE NOT (t.presence_source <> 'ASSERTED' AND NOT t.active AND
		(t.last_activity_time IS NULL OR excluded.last_activity_time >= t.last_activity_time))
		AND (t.incarnation IS NULL OR excluded.incarnation = t.incarnation) AND t.tenant_id = 'a'`
	child := func(tx *gorm.DB, token string) error {
		return tx.Exec(`INSERT INTO "device-state".latest_measurements
			(tenant_id, device_token, name, value, occurred_time) VALUES ('a', ?, 'temperature', 23, ?)`, token, report).Error
	}
	// The v1.17 fold of a first report into the row it read: its stamp (the event's, received
	// before the fact) replaces the stored one only when strictly later.
	fold := func(tx *gorm.DB, row DeviceState, active bool) error {
		var presenceAt any
		if !active {
			presenceAt = report
		}
		anchors, anchorsAt := row.ScopeAnchors, row.ScopeAnchorsAt
		if !anchorsAt.Valid || anchorsAt.Time.Before(report) {
			anchors, anchorsAt = ownerSet([]string{"customer:old"}), sql.NullTime{Time: report, Valid: true}
		}
		return tx.Exec(`UPDATE "device-state".device_states SET active = ?, last_activity_time = ?, presence_time = ?,
			scope_anchors = ?, scope_anchors_at = ? WHERE id = ?`, active, report, presenceAt, anchors, anchorsAt, row.ID).Error
	}
	writers := map[string]func(token string) error{
		"presence": func(token string) error {
			return api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
				if err := tx.Exec(upsert+lockArm, token, 23, false, nil, nil, nil).Error; err != nil {
					return err
				}
				var rows []DeviceState
				if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("device_token = ?", token).Find(&rows).Error; err != nil {
					return err
				}
				if len(rows) != 1 {
					return fmt.Errorf("v1.17 lock read found %d of 1 parents", len(rows))
				}
				if err := fold(tx, rows[0], false); err != nil {
					return err
				}
				return child(tx, token)
			})
		},
		"heartbeat": func(token string) error {
			return api.RDB.DB(ctx).Transaction(func(tx *gorm.DB) error {
				res := tx.Exec(upsert+heartbeatArm, token, 23, true, report, ownerSet([]string{"customer:old"}), report)
				if res.Error != nil {
					return res.Error
				}
				if res.RowsAffected == 0 {
					var rows []DeviceState
					if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("device_token = ?", token).Find(&rows).Error; err != nil {
						return err
					}
					for _, row := range rows {
						if err := fold(tx, row, true); err != nil {
							return err
						}
					}
				}
				return child(tx, token)
			})
		},
	}
	for _, path := range []string{"presence", "heartbeat"} {
		t.Run(path, func(t *testing.T) {
			applied, err := api.ApplyDeviceOwnership(ctx, path, []string{"customer:new"}, at, 23)
			require.NoError(t, err)
			require.True(t, applied)

			require.NoError(t, writers[path](path), "the v1.17 writer's batch failed (H1)")
			rows := visibleLegacyStates(t, api, ctx, path)
			require.Len(t, rows, 1, "the v1.17 writer acknowledged a report whose device is not visible (H2)")
			require.Equal(t, eventIncarnation(23), rows[0].Incarnation)
			require.True(t, rows[0].LastActivityTime.Valid)
			require.Equal(t, path == "presence", rows[0].PresenceTime.Valid)
			var readings []LatestMeasurement
			require.NoError(t, api.RDB.DB(ctx).Where("device_token = ?", path).Find(&readings).Error)
			require.Len(t, readings, 1)
			requirePendingOwnership(t, api, ctx, path, 1)

			// The upgraded sweep hands the fact to the row the old writer created.
			_, err = api.SettlePendingOwnership(ctx)
			require.NoError(t, err)
			rows = visibleLegacyStates(t, api, ctx, path)
			require.Len(t, rows, 1)
			require.Equal(t, ownerSet([]string{"customer:new"}), rows[0].ScopeAnchors)
			require.True(t, rows[0].ScopeAnchorsAt.Time.Equal(at.Add(ownershipSettle)))
			requirePendingOwnership(t, api, ctx, path, 0)
		})
	}
}

func visibleLegacyStates(t *testing.T, api *Api, ctx context.Context, token string) []DeviceState {
	t.Helper()
	var rows []DeviceState
	require.NoError(t, api.RDB.DB(ctx).Where("device_token = ?", token).Find(&rows).Error)
	return rows
}

func requirePendingOwnership(t *testing.T, api *Api, ctx context.Context, token string, want int64) {
	t.Helper()
	var n int64
	require.NoError(t, api.RDB.DB(ctx).Model(&PendingOwnership{}).Where("device_token = ?", token).Count(&n).Error)
	require.Equal(t, want, n, "pending ownership rows for %s", token)
	var hidden int64
	require.NoError(t, api.RDB.DB(ctx).Unscoped().Model(&DeviceState{}).
		Where("device_token = ? AND deleted_at IS NOT NULL", token).Count(&hidden).Error)
	require.Zero(t, hidden, "a hidden device_states row for %s", token)
}
