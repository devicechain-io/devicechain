// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	cj "github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Uses the migration-backed PostgreSQL harness (DC_IT_PGPORT / DC_IT_PGHOST).
func TestAssignArtifactRefusesPausedOlderIncarnationOnPostgres(t *testing.T) {
	e := newPGRollouts(t, 1)
	api := e.replica()
	api.SetControlPolicySource(func(_ context.Context, tenant string) (cj.Policy, error) {
		return cj.Policy{TenantId: tenant, Requested: control.ModeInherit, Effective: control.ModeShadow}, nil
	})
	err := exerciseStaleAssignment(t, api, e.ctx(), "dev-0", "fw-2", func(ctx context.Context) error {
		_, err := api.AssignArtifact(ctx, "dev-0", "fw-2")
		return err
	})
	requireRefusal(t, err, "DEVICE_REPLACED")
}

func TestStaleWriterCannotSupersedeReplacementBetweenHistoryAndCurrentReadOnPostgres(t *testing.T) {
	e := newPGRollouts(t, 1)
	a, b := e.replica(), e.replica()
	ctx, cancel := context.WithTimeout(e.ctx(), 30*time.Second)
	defer cancel()
	e.devices.incarnations = map[string]uint64{e.tenant + "/dev-0": 17}

	// The history SELECT already has its snapshot. Commit B on another connection
	// before returning to A, whose current-row SELECT gets a fresh snapshot.
	var before *UpdateAssignmentView
	require.NoError(t, a.RDB.DB(ctx).Callback().Row().After("gorm:row").Register("test:replace", func(tx *gorm.DB) {
		key := e.tenant + "/dev-0"
		if e.devices.incarnations[key] != 17 || !slices.Contains(tx.Statement.Selects, "MAX(device_incarnation)") {
			return
		}
		e.devices.incarnations[key] = 23
		replacement, err := b.AssignArtifact(ctx, "dev-0", "fw-2")
		require.NoError(t, err)
		require.EqualValues(t, 23, replacement.Assignment.DeviceIncarnation.Int64)
		before, err = b.AssignmentByToken(ctx, replacement.Assignment.Token)
		require.NoError(t, err)
	}))
	_, err := a.AssignArtifact(ctx, "dev-0", "fw-2")
	require.NotNil(t, before)
	assertReplacementUnchanged(t, b, ctx, "dev-0", before)
	requireRefusal(t, err, CodeDeviceReplaced)
}

func TestConcurrentDirectAssignmentsReturnTypedConflictOnPostgres(t *testing.T) {
	e := newPGRollouts(t, 1)
	e.availableArtifact(t, "fw-1", "0.9.0", []byte("firmware one"))
	api := e.replica()
	ctx, cancel := context.WithTimeout(e.ctx(), 30*time.Second)
	defer cancel()
	artifact, err := api.ArtifactByToken(ctx, "fw-1")
	require.NoError(t, err)
	db := api.RDB.DB(ctx)
	held := db.Begin()
	require.NoError(t, held.Error)
	defer held.Rollback()
	var pid int
	require.NoError(t, held.Raw("SELECT pg_backend_pid()").Scan(&pid).Error)
	winner, err := api.assignInTx(ctx, held, "dev-0", artifact, DeviceFacts{Incarnation: 1}, assignmentReuseCurrent, nil)
	require.NoError(t, err)

	done := make(chan error, 1)
	go func() {
		_, err := api.AssignArtifact(ctx, "dev-0", "fw-2")
		done <- err
	}()
	// Only commit once the second writer has passed the current-row read and
	// reached the unique index. Query server lock metadata, not tenant rows.
	require.Eventually(t, func() bool {
		var waiting bool
		return db.Raw(`SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE ? = ANY(pg_blocking_pids(pid)) AND query ILIKE 'INSERT INTO %update_assignments%')`, pid).
			Scan(&waiting).Error == nil && waiting
	}, 10*time.Second, 10*time.Millisecond)
	require.NoError(t, held.Commit().Error)
	select {
	case err := <-done:
		requireRefusal(t, err, CodeUpdateInProgress)
	case <-ctx.Done():
		t.Fatal("second assignment did not finish after the winner committed")
	}
	require.Empty(t, e.desired.sent)
	var assignments []UpdateAssignment
	require.NoError(t, db.Find(&assignments).Error)
	require.Len(t, assignments, 1)
	require.Equal(t, winner.Assignment.ID, assignments[0].ID)
	require.False(t, assignments[0].SupersededAt.Valid)
	var attempts []UpdateAttempt
	require.NoError(t, db.Find(&attempts).Error)
	require.Len(t, attempts, 1)
	require.Equal(t, winner.Assignment.ID, attempts[0].AssignmentId)
}

func TestRolloutAdoptionWaitsForConcurrentSupersedeOnPostgres(t *testing.T) {
	e := newPGRollouts(t, 1)
	a := e.replica()
	ctx, cancel := context.WithTimeout(e.ctx(), 30*time.Second)
	defer cancel()
	staleFacts := DeviceFacts{Incarnation: 17, Profile: "gateway"}
	e.devices.incarnations = map[string]uint64{e.tenant + "/dev-0": 17} // the rollout freezes the device the stale facts name
	a.Devices = deviceLookupFunc(func(context.Context, string, string) (DeviceFacts, bool, error) {
		return staleFacts, true, nil
	})
	old, err := a.AssignArtifact(ctx, "dev-0", "fw-2")
	require.NoError(t, err)
	_, err = a.CreateRollout(ctx, RolloutCreateRequest{Token: "r1", ArtifactToken: "fw-2", GroupToken: "fleet", MaxInFlight: 1})
	require.NoError(t, err)
	a.Devices = &syncDevices{err: errors.New("hold inline dispatch")}
	r, err := a.StartRollout(ctx, "r1")
	require.NoError(t, err)
	a.Devices = deviceLookupFunc(func(context.Context, string, string) (DeviceFacts, bool, error) {
		return staleFacts, true, nil
	})

	// Hold the hand assignment's supersede uncommitted: dispatch must wait on the old row,
	// then recheck currentness instead of binding the rollout to the superseded assignment.
	db := a.RDB.DB(ctx)
	hand := db.Begin()
	require.NoError(t, hand.Error)
	defer hand.Rollback()
	var handPID int
	require.NoError(t, hand.Raw("SELECT pg_backend_pid()").Scan(&handPID).Error)
	replacement, err := a.assignInTx(ctx, hand, "dev-0", &old.Artifact, DeviceFacts{Incarnation: 23, Profile: "gateway"}, assignmentReuseCurrent, nil)
	require.NoError(t, err)
	type outcome struct {
		result RolloutStepResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		res, err := a.StepRollout(ctx, r.Rollout.ID)
		done <- outcome{res, err}
	}()
	// Observe the actual server lock wait, avoiding a scheduler-dependent sleep assertion.
	deadline := time.After(10 * time.Second)
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	waiting := false
	for !waiting {
		select {
		case got := <-done:
			t.Fatalf("dispatch returned before supersede committed: %+v, %v", got.result, got.err)
		case <-deadline:
			t.Fatal("dispatch never waited for the superseding transaction")
		case <-tick.C:
			var blockers int64
			// Server lock metadata only; no tenant data is read by this diagnostic query.
			require.NoError(t, db.Raw("SELECT count(*) FROM pg_stat_activity WHERE ? = ANY(pg_blocking_pids(pid))", handPID).
				Scan(&blockers).Error)
			waiting = blockers > 0
		}
	}
	require.NoError(t, hand.Commit().Error)
	select {
	case got := <-done:
		require.NoError(t, got.err)
		require.Zero(t, got.result.Dispatched)
		require.Equal(t, 1, got.result.Skipped)
	case <-ctx.Done():
		t.Fatal("dispatch did not resume after supersede committed")
	}
	targets, err := a.RolloutTargets(ctx, "r1", RolloutTargetCriteria{Pagination: paginationAll()})
	require.NoError(t, err)
	require.Len(t, targets.Results, 1)
	target := targets.Results[0].Target
	require.Equal(t, TargetSkipped, target.Status)
	require.Equal(t, CodeDeviceReplaced, target.SkipCode)
	require.False(t, target.AssignmentId.Valid, "never bind the superseded assignment")
	current, err := a.AssignmentByToken(ctx, replacement.Assignment.Token)
	require.NoError(t, err)
	require.False(t, current.Assignment.SupersededAt.Valid)
}
