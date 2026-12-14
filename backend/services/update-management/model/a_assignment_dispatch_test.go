// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/devicechain-io/dc-microservice/conflict"
	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestStaleWriterCannotSupersedeReplacementBetweenHistoryAndCurrentRead(t *testing.T) {
	e := newUpdateEnv(t)
	ctx := tenantCtx("acme")
	e.availableArtifact(t, "acme", "fw-1", "1.0.0", []byte("firmware"))
	e.devices.incarnations = map[string]uint64{"acme/dev-1": 23}
	replacement, err := e.api.AssignArtifact(ctx, "dev-1", "fw-1")
	require.NoError(t, err)
	before, err := e.api.AssignmentByToken(ctx, replacement.Assignment.Token)
	require.NoError(t, err)

	// SQLite has one snapshot per transaction. Hide the replacement only from MAX
	// to reproduce the two snapshots PostgreSQL sees at READ COMMITTED.
	hidden := false
	require.NoError(t, e.api.RDB.DB(ctx).Callback().Row().Before("gorm:row").Register("test:old_history", func(tx *gorm.DB) {
		if !hidden && slices.Contains(tx.Statement.Selects, "MAX(device_incarnation)") {
			hidden = true
			tx.Where("id <> ?", replacement.Assignment.ID)
		}
	}))
	e.devices.incarnations["acme/dev-1"] = 17
	_, err = e.api.AssignArtifact(ctx, "dev-1", "fw-1")
	require.True(t, hidden)
	e.devices.incarnations["acme/dev-1"] = 23
	assertReplacementUnchanged(t, e.api, ctx, "dev-1", before)
	requireRefusal(t, err, CodeDeviceReplaced)
}

func TestDispatchDatabaseFailureDoesNotSkipCanary(t *testing.T) {
	e := newRolloutEnv(t, 4)
	e.availableArtifact(t, "acme", "fw-1", "1.0.0", []byte("firmware one"))
	exerciseDispatchDatabaseFailure(t, e.api, tenantCtx("acme"), "fw-1", ota.StateUpdated)
}

func TestDispatchDatabaseFailureDoesNotRetryAsSameArtifactRace(t *testing.T) {
	e := newRolloutEnv(t, 4)
	exerciseDispatchDatabaseFailure(t, e.api, tenantCtx("acme"), "fw-2", ota.StateFailed)
}

func exerciseDispatchDatabaseFailure(t *testing.T, api *Api, ctx context.Context, token string, state ota.State) {
	t.Helper()
	api.RolloutSafety = true
	old, err := api.AssignArtifact(ctx, "dev-3", token)
	require.NoError(t, err)
	db := api.RDB.DB(ctx)
	require.NoError(t, db.Model(&UpdateAttempt{}).Where("id = ?", old.Attempt.ID).
		Update("state", string(state)).Error)
	before, err := api.AssignmentByToken(ctx, old.Assignment.Token)
	require.NoError(t, err)
	desired := &recorder{}
	api.Desired = desired
	req := stagedRequest()
	req.Cohorts[0].ManualPromotion = false
	_, err = api.CreateRollout(ctx, req)
	require.NoError(t, err)
	devices := api.Devices
	api.Devices = &syncDevices{err: errors.New("hold inline dispatch")}
	r, err := api.StartRollout(ctx, req.Token)
	require.NoError(t, err)
	api.Devices = devices

	// Fail the actual INSERT after the old assignment was superseded. Rolling
	// back the savepoint makes that old row current again, not a race winner.
	fail := false
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register("test:fail_attempt", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*UpdateAttempt); ok && fail {
			fail = false // A spurious retry inside the same step would succeed.
			// A rewritten table name is ignored by the PostgreSQL insert path, so
			// fail the statement itself.
			_ = tx.AddError(errors.New("insert into missing_update_attempts failed"))
		}
	}))
	for range 2 {
		fail = true
		_, stepErr := api.StepRollout(ctx, r.Rollout.ID)
		v, err := api.RolloutByToken(ctx, req.Token)
		require.NoError(t, err)
		require.Zero(t, v.Rollout.CurrentCohort)
		require.Equal(t, 4, v.Progress.Pending, "dispatch error %v, skipped %d", stepErr, v.Progress.Skipped)
		require.ErrorContains(t, stepErr, "missing_update_attempts")
		after, err := api.AssignmentByToken(ctx, old.Assignment.Token)
		require.NoError(t, err)
		require.Equal(t, before, after)
		require.Empty(t, desired.sent)
	}
	res, err := api.StepRollout(ctx, r.Rollout.ID)
	require.NoError(t, err)
	require.Equal(t, 1, res.Dispatched)
	require.Zero(t, res.Skipped)
	require.Len(t, desired.sent, 1)
	require.Equal(t, "dev-3", desired.sent[0].device)
}

func TestDirectAssignmentClassifiesOnlyCurrentIndexConflict(t *testing.T) {
	e := newUpdateEnv(t)
	ctx := tenantCtx("acme")
	e.availableArtifact(t, "acme", "fw-1", "1.0.0", []byte("firmware"))
	// Deliver the named conflict at INSERT, with no winner readable in the failed
	// transaction. PostgreSQL exercises the actual lock wait in the integration test.
	collision := &conflict.Error{Constraint: "uix_update_assignments_current"}
	require.NoError(t, e.api.RDB.DB(ctx).Callback().Create().Before("gorm:create").Register("test:assignment_collision", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*UpdateAssignment); ok {
			_ = tx.AddError(collision)
		}
	}))
	_, err := e.api.AssignArtifact(ctx, "dev-1", "fw-1")
	requireRefusal(t, err, CodeUpdateInProgress)

	collision = &conflict.Error{Constraint: "uix_update_assignments_tenant_token"}
	_, err = e.api.AssignArtifact(ctx, "dev-1", "fw-1")
	require.ErrorIs(t, err, collision)
	require.Empty(t, e.desired.sent)
}

// A failed assignment insert is a race only when it is a unique-constraint conflict. Any
// other failure stays an error even when a current row happens to be readable.
func TestAssignmentInsertFailureIsNotReportedAsUpdateInProgress(t *testing.T) {
	e := newUpdateEnv(t)
	ctx := tenantCtx("acme")
	e.availableArtifact(t, "acme", "fw-1", "1.0.0", []byte("firmware"))
	boom := errors.New("storage unavailable")
	armed := true
	require.NoError(t, e.api.RDB.DB(ctx).Callback().Create().Before("gorm:create").Register("test:fail_assignment", func(tx *gorm.DB) {
		dest, ok := tx.Statement.Dest.(*UpdateAssignment)
		if !ok || !armed || dest.Token == "rival" {
			return
		}
		armed = false
		rival := *dest
		rival.ID, rival.Token = 0, "rival"
		require.NoError(t, tx.Session(&gorm.Session{NewDB: true}).Create(&rival).Error)
		_ = tx.AddError(boom)
	}))
	_, err := e.api.AssignArtifact(ctx, "dev-1", "fw-1")
	require.ErrorIs(t, err, boom)
	var re *RefusalError
	require.False(t, errors.As(err, &re), "a non-conflict failure must not become %v", re)
}
