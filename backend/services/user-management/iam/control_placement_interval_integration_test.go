// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package iam

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/partition"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// intervalFixture admits one owner-assisted request for the tenant and returns its stored row
// and route. Nothing in this build can release it, so the tests park it themselves.
func intervalFixture(t *testing.T) (*Store, *gorm.DB, journalRequest, int) {
	t.Helper()
	s, db, key := claimsStore(t, false)
	ctx := t.Context()
	table, err := s.EnsurePlacement(ctx, partition.DefaultP)
	require.NoError(t, err)
	vp := table.VPartition(s.db.Microservice.InstanceId, key.tenant)
	_, err = testCoordinator(s).Request(ctx, requested(key.tenant))
	require.NoError(t, err)
	var row journalRequest
	require.NoError(t, db.Where("tenant_id = ?", key.tenant).Take(&row).Error)
	var interval controlPlacementInterval
	require.NoError(t, db.Where("tenant_id = ?", key.tenant).Take(&interval).Error)
	require.True(t, interval.Protected)
	require.Equal(t, vp, interval.VPartition)
	require.EqualValues(t, row.PlacementEpoch, interval.FromGeneration)
	require.Equal(t, row.Epoch, interval.FirstEpoch)
	return s, db, row, vp
}

// finish parks the request as a completed ENFORCE activation, or as a completed SHADOW return
// after it, and settles the interval the way the coordinator does when a request finishes.
func finish(t *testing.T, db *gorm.DB, row journalRequest, target string) {
	t.Helper()
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&journalRequest{}).Where("tenant_id = ? AND epoch = ?", row.TenantId, row.Epoch).
			Updates(map[string]any{"phase": completeActivation, "target": target, "finished_at": time.Now(), "lease_owner": nil}).Error; err != nil {
			return err
		}
		return settleInterval(tx, row.TenantId, row.Incarnation)
	}))
}

func continuousNow(t *testing.T, s *Store, row journalRequest) bool {
	t.Helper()
	var ok bool
	require.NoError(t, s.advanceActivation(t.Context(), row.key(), func(tx *gorm.DB, _ ControlAdmissionPolicyRevision, place activationPlace) error {
		var err error
		ok, err = row.continuous(tx, place)
		return err
	}))
	return ok
}

// legacyMove is a placement change as any release writes it: the row change, then the
// generation bump, in one transaction on whatever connection it is given.
func legacyMove(db *gorm.DB, change string, args ...any) error {
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SELECT 1 FROM iam_partition_config WHERE id = 1 FOR UPDATE").Error; err != nil {
			return err
		}
		if err := tx.Exec(change, args...).Error; err != nil {
			return err
		}
		return tx.Exec("UPDATE iam_partition_config SET generation = generation + 1 WHERE id = 1").Error
	})
}

func TestClaimsV20IntervalFencesEveryPlacementWriter(t *testing.T) {
	s, db, row, vp := intervalFixture(t)
	ctx := t.Context()
	other := (vp + 1) % partition.DefaultP

	// This release's own writers answer with the fence before writing.
	require.ErrorIs(t, s.AssignVPartition(ctx, vp, 1), errActivationFenced)
	require.ErrorIs(t, s.SetTenantOverride(ctx, row.TenantId, other), errActivationFenced)

	// A writer that knows nothing of activations (the previous release during a rolling upgrade)
	// is refused by the database with an ordinary statement error, and its connection carries on.
	for name, change := range map[string]func() error{
		"assignment": func() error {
			return legacyMove(db, "UPDATE iam_vpartition_assignments SET shard_group = 1 WHERE vpartition = ?", vp)
		},
		"pin": func() error {
			return legacyMove(db, "INSERT INTO iam_tenant_vpartition_overrides (tenant_token, vpartition, created_at, updated_at) VALUES (?, ?, now(), now())", row.TenantId, other)
		},
	} {
		err := change()
		require.Equal(t, "55006", rdb.SQLState(err), name)
		require.ErrorContains(t, err, "held by a control activation", name)
		var one int
		require.NoError(t, db.Raw("SELECT 1").Scan(&one).Error, "the writer's connection survives the refusal")
	}
	// Another tenant's vpartition still moves, and this tenant's interval stays whole.
	require.NoError(t, legacyMove(db, "UPDATE iam_vpartition_assignments SET shard_group = 1 WHERE vpartition = ?", other))
	require.True(t, continuousNow(t, s, row), "an unrelated move is not a break")

	// Under a strict-isolation default, any route change is refused, with a hint, never admitted.
	require.NoError(t, db.Connection(func(conn *gorm.DB) error {
		require.NoError(t, conn.Exec("SET default_transaction_isolation = 'repeatable read'").Error)
		defer func() { require.NoError(t, conn.Exec("RESET default_transaction_isolation").Error) }()
		err := legacyMove(conn, "UPDATE iam_vpartition_assignments SET shard_group = 0 WHERE vpartition = ?", other)
		require.Equal(t, "55006", rdb.SQLState(err))
		require.ErrorContains(t, err, "READ COMMITTED")
		return nil
	}))
}

// A released ENFORCE keeps its route protected. Once a SHADOW return completes the route may
// move, and any move closes the interval for good: moving back to the same group is not
// continuity. The negative control runs the same away-and-back with the pin capture disabled and
// shows the judge would then be fooled.
func TestClaimsV20IntervalAwayAndBackIsNotContinuity(t *testing.T) {
	for _, capture := range []bool{true, false} {
		name := "captured"
		if !capture {
			name = "negative control: pin capture disabled"
		}
		t.Run(name, func(t *testing.T) {
			s, db, row, vp := intervalFixture(t)
			ctx := t.Context()
			finish(t, db, row, "ENFORCE")
			require.ErrorIs(t, s.SetTenantOverride(ctx, row.TenantId, (vp+1)%partition.DefaultP), errActivationFenced, "released ENFORCE stays protected")
			require.True(t, continuousNow(t, s, row))
			// The SHADOW return after it lifts the fence; the ENFORCE row is still what a
			// stale reader would check.
			require.NoError(t, db.Model(&controlPlacementInterval{}).Where("tenant_id = ?", row.TenantId).UpdateColumn("protected", false).Error)
			if !capture {
				require.NoError(t, db.Exec("ALTER TABLE iam_tenant_vpartition_overrides DISABLE TRIGGER guard_control_placement_override").Error)
			}
			away := legacyMove(db, "INSERT INTO iam_tenant_vpartition_overrides (tenant_token, vpartition, created_at, updated_at) VALUES (?, ?, now(), now())", row.TenantId, (vp+1)%partition.DefaultP)
			require.NoError(t, away)
			require.NoError(t, legacyMove(db, "DELETE FROM iam_tenant_vpartition_overrides WHERE tenant_token = ?", row.TenantId))
			if !capture {
				require.True(t, continuousNow(t, s, row), "without the capture the away-and-back goes unseen")
				return
			}
			require.False(t, continuousNow(t, s, row), "the route came back, the interval did not")
			var interval controlPlacementInterval
			require.NoError(t, db.Where("tenant_id = ?", row.TenantId).Take(&interval).Error)
			require.NotNil(t, interval.BrokenGeneration)
			require.Greater(t, *interval.BrokenGeneration, int64(row.PlacementEpoch))
			// A new admission opens a new interval; the broken one never reopens.
			ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			next := requested(row.TenantId)
			next.RequestID = "again"
			_, err := testCoordinator(s).Request(ctx, next)
			require.NoError(t, err)
			var n int64
			require.NoError(t, db.Model(&controlPlacementInterval{}).Where("tenant_id = ?", row.TenantId).Count(&n).Error)
			require.EqualValues(t, 2, n)
		})
	}
}

// A purge ends the incarnation: deleting the pin after the tenant row is gone closes the interval
// instead of blocking the purge.
func TestClaimsV20IntervalClosesWhenThePurgeRemovesThePin(t *testing.T) {
	_, db, row, vp := intervalFixture(t)
	require.NoError(t, db.Exec("ALTER TABLE iam_tenant_vpartition_overrides DISABLE TRIGGER guard_control_placement_override").Error)
	require.NoError(t, legacyMove(db, "INSERT INTO iam_tenant_vpartition_overrides (tenant_token, vpartition, created_at, updated_at) VALUES (?, ?, now(), now())", row.TenantId, vp))
	require.NoError(t, db.Exec("ALTER TABLE iam_tenant_vpartition_overrides ENABLE ALWAYS TRIGGER guard_control_placement_override").Error)
	require.NoError(t, db.Exec("UPDATE iam_tenants SET purge_state = 'purging' WHERE token = ?", row.TenantId).Error)
	require.NoError(t, legacyMove(db, "DELETE FROM iam_tenant_vpartition_overrides WHERE tenant_token = ?", row.TenantId))
	var interval controlPlacementInterval
	require.NoError(t, db.Where("tenant_id = ?", row.TenantId).Take(&interval).Error)
	require.NotNil(t, interval.BrokenGeneration)
	require.False(t, interval.Protected)
}
