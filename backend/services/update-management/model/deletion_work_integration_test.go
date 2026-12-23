// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ota"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/devicechain-io/dc-microservice/test/handoffqual"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func TestDeletionWorkOnPostgres(t *testing.T) {
	for _, failTable := range []string{"update_attempts", "update_rollout_targets"} {
		t.Run(failTable, func(t *testing.T) {
			e := newPGRollouts(t, 1)
			a, ctx := e.replica(), e.ctx()
			db := e.mgr.DB(ctx)
			e.start(t, a, "r1", 1)
			attempts := e.inFlightAttempts(t, a)
			require.Len(t, attempts, 1)
			row := attempts[0]
			require.NoError(t, db.Model(&row).Update("last_report_at", time.Now().Add(-2*a.Policy.Acknowledge)).Error)
			require.NoError(t, a.recordInstalled(ctx, "dev-0", 1, "firmware", "1.0.0", "", time.Now(), InstalledSourceInventory))
			fault := errors.New("injected deletion failure")
			require.NoError(t, db.Callback().Update().Before("gorm:update").Register("test:deletion-fault", func(tx *gorm.DB) {
				values, _ := tx.Statement.Dest.(map[string]any)
				if tx.Statement.Table == failTable && (failTable != "update_rollout_targets" || values["status"] == TargetCancelled) {
					deadline, bounded := tx.Statement.Context.Deadline()
					require.True(t, bounded && time.Until(deadline) <= deletionInlineTimeout, "inline cleanup must have a deadline within its budget")
					tx.AddError(fault)
				}
			}))
			err := a.DeviceDeleted(ctx, "dev-0", 1, time.Now())
			require.ErrorIs(t, err, fault)
			require.ErrorAs(t, err, new(*DeletionCleanupError))
			require.NoError(t, db.Callback().Update().Remove("test:deletion-fault"))
			var installed int64
			require.NoError(t, db.Model(&DeviceInstalledComponent{}).Count(&installed).Error)
			require.Zero(t, installed, "installed rows were committed separately")
			want := []string{ota.KindUpdateAssignment}
			if failTable == "update_rollout_targets" {
				moved, err := a.tickOne(ctx, row.ID, time.Now())
				require.NoError(t, err)
				require.Empty(t, moved, "the deadline worker must see the committed cancellation")
				want = append(want, ota.KindUpdateCancel)
			}
			require.NoError(t, db.Model(&deviceDeletionWork{}).Where("device_token = ?", "dev-0").
				Update("attempted_at", gorm.Expr("clock_timestamp() - interval '2 minutes'")).Error)
			// The consumer can settle the final delivery. A fresh API takes over without redelivery.
			worker := e.replica()
			require.NoError(t, worker.SweepDeviceDeletions(t.Context()))
			require.NoError(t, db.First(&row, row.ID).Error)
			require.Equal(t, string(ota.StateCancelled), row.State)
			require.Equal(t, 1, e.progress(t, worker, "r1").Cancelled)
			require.Equal(t, want, e.desired.kinds(t, "dev-0"))
			require.ErrorIs(t, db.Take(&deviceDeletionWork{}).Error, gorm.ErrRecordNotFound)
		})
	}

	t.Run("replacement and settled history", func(t *testing.T) {
		e := newPGRollouts(t, 1)
		a, ctx := e.replica(), e.ctx()
		db := e.mgr.DB(ctx)
		old, err := a.AssignArtifact(ctx, "dev-0", "fw-2")
		require.NoError(t, err)
		require.NoError(t, db.Model(&old.Assignment).Update("component", "radio").Error)
		require.NoError(t, db.Callback().Update().Before("gorm:update").Register("test:no-cancel", func(tx *gorm.DB) {
			if tx.Statement.Table == "update_attempts" {
				tx.AddError(errors.New("attempt unavailable"))
			}
		}))
		require.ErrorAs(t, a.DeviceDeleted(ctx, "dev-0", 1, time.Now()), new(*DeletionCleanupError))
		require.NoError(t, db.Callback().Update().Remove("test:no-cancel"))
		e.devices.incarnations = map[string]uint64{e.tenant + "/dev-0": 23}
		a.disabled.forget(e.tenant + "/dev-0")
		replacement, err := a.AssignArtifact(ctx, "dev-0", "fw-2")
		require.NoError(t, err)
		require.NoError(t, a.recordInstalled(ctx, "dev-0", 23, "firmware", "2.0.0", "", time.Now(), InstalledSourceInventory))
		replacement, err = a.AssignmentByToken(ctx, replacement.Assignment.Token)
		require.NoError(t, err)
		history, attempts := make([]UpdateAssignment, 200), make([]UpdateAttempt, 200)
		for i := range history {
			history[i] = old.Assignment
			history[i].ID, history[i].Token = 0, fmt.Sprintf("past-%d", i)
			history[i].SupersededAt = sql.NullTime{Time: time.Now(), Valid: true}
		}
		require.NoError(t, db.Create(&history).Error)
		for i := range attempts {
			attempts[i] = old.Attempt
			attempts[i].ID, attempts[i].Token = 0, history[i].Token
			attempts[i].AssignmentId, attempts[i].State = history[i].ID, string(ota.StateCancelled)
		}
		require.NoError(t, db.Create(&attempts).Error)
		reads := 0
		require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:count-attempts", func(tx *gorm.DB) {
			if tx.Statement.Table == "update_attempts" {
				reads++
			}
		}))
		require.NoError(t, db.Model(&deviceDeletionWork{}).Where("device_token = ?", "dev-0").
			Update("attempted_at", gorm.Expr("clock_timestamp() - interval '2 minutes'")).Error)
		before := len(e.desired.sent)
		require.NoError(t, e.replica().SweepDeviceDeletions(t.Context()))
		require.Less(t, reads, 10, "settled history must be filtered before loading attempts")
		require.Len(t, e.desired.sent, before)
		after, err := a.AssignmentByToken(ctx, replacement.Assignment.Token)
		require.NoError(t, err)
		require.Equal(t, replacement, after)
		var installed []DeviceInstalledComponent
		require.NoError(t, db.Find(&installed).Error)
		require.Len(t, installed, 1)
		require.EqualValues(t, 23, installed[0].DeviceIncarnation)
		require.ErrorIs(t, db.Take(&deviceDeletionWork{}).Error, gorm.ErrRecordNotFound)
	})
}

func TestDeletionClaimRenewalOnPostgres(t *testing.T) {
	e := newPGRollouts(t, 1)
	a, b := e.replica(), e.replica()
	ctx, cancel := context.WithTimeout(e.ctx(), 10*time.Second)
	defer cancel()
	db := e.mgr.DB(ctx)
	_, err := a.AssignArtifact(ctx, "dev-0", "fw-2")
	require.NoError(t, err)

	const checkpoint = handoffqual.Point("before attempt write")
	pause := handoffqual.ArmCheckpoint(checkpoint)
	a.beforeSave = func(UpdateAttempt) { _ = pause.Hit(ctx, handoffqual.Mark{Point: checkpoint}) }
	deleted := time.Now()
	done := make(chan error, 1)
	go func() { done <- a.DeviceDeleted(ctx, "dev-0", 1, deleted) }()
	require.NoError(t, pause.Wait(ctx))
	var original deviceDeletionWork
	require.NoError(t, db.Take(&original).Error)
	require.NoError(t, original.receipt(db).Update("attempted_at", gorm.Expr("clock_timestamp() - interval '15 seconds'")).Error)
	claim, err := b.claimDeletion(ctx, e.tenant)
	require.NoError(t, err)
	require.Empty(t, claim.ClaimId, "the live delivery has priority")
	require.NoError(t, original.receipt(db).Update("attempted_at", gorm.Expr("clock_timestamp() - interval '2 minutes'")).Error)
	locked := db.Begin()
	defer locked.Rollback()
	require.NoError(t, original.receipt(locked).Clauses(clause.Locking{Strength: clause.LockingStrengthUpdate}).
		Find(&deviceDeletionWork{}).Error)
	claim, err = b.claimDeletion(ctx, e.tenant)
	require.NoError(t, err)
	require.Empty(t, claim.ClaimId, "the sweep skips a locked receipt")
	require.NoError(t, locked.Rollback().Error)

	renewed := original
	renewed.AttemptedAt = time.Time{}
	require.NoError(t, b.storeDeletion(ctx, &renewed))
	require.NotEqual(t, original.ClaimId, renewed.ClaimId)
	require.NoError(t, pause.Release())
	require.NoError(t, <-done)
	var current deviceDeletionWork
	require.NoError(t, db.Take(&current).Error)
	require.Equal(t, renewed.ClaimId, current.ClaimId, "stale completion must preserve the renewed receipt")
	require.NoError(t, db.Delete(&current).Error)
}

func TestDeletionSweepProgressAndPurgeOnPostgres(t *testing.T) {
	e := newPGRollouts(t, 1)
	a, ctx := e.replica(), e.ctx()
	db := e.mgr.DB(ctx)
	view, err := a.AssignArtifact(ctx, "dev-0", "fw-2")
	require.NoError(t, err)
	require.NoError(t, db.Delete(&view.Attempt).Error) // Missing attempts must retain their receipt.
	old := time.Now().Add(-2 * time.Minute)
	poison := deviceDeletionWork{TenantId: e.tenant, DeviceToken: "dev-0", DeviceIncarnation: 1, DeletedAt: old, AttemptedAt: old, ClaimId: "old"}
	require.NoError(t, db.Create(&poison).Error)
	healthy := poison
	healthy.DeviceToken, healthy.AttemptedAt = "empty", old.Add(time.Second)
	require.NoError(t, db.Create(&healthy).Error)
	other := healthy
	other.TenantId, other.DeviceToken = e.tenant+"-other", "dev-0"
	otherDB := e.mgr.DB(tenantCtx(other.TenantId))
	require.NoError(t, otherDB.Create(&other).Error)
	require.ErrorIs(t, a.SweepDeviceDeletions(t.Context()), core.ErrPassPartial)
	require.ErrorIs(t, healthy.receipt(db).Take(&deviceDeletionWork{}).Error, gorm.ErrRecordNotFound)
	require.ErrorIs(t, otherDB.Take(&deviceDeletionWork{}).Error, gorm.ErrRecordNotFound)
	require.NoError(t, db.Take(&poison).Error)
	require.True(t, poison.AttemptedAt.After(old.Add(time.Second)))

	require.NoError(t, a.recordInstalled(ctx, "dev-0", 1, "firmware", "1.0.0", "", time.Now(), InstalledSourceInventory))
	require.NoError(t, poison.receipt(db).Update("attempted_at", old).Error)
	system := core.WithSystemContext(t.Context())
	admin := e.mgr.DB(system)
	plan, err := tenantpurge.Classify(system, admin)
	require.NoError(t, err)
	_, err = tenantpurge.PlantFence(system, admin, plan, e.tenant, old, old, nil)
	require.NoError(t, err)
	require.ErrorIs(t, a.DeviceDeleted(ctx, "dev-1", 2, old), rdb.ErrTenantPurged)
	require.NoError(t, a.SweepDeviceDeletions(t.Context()))
	// The fence can also be planted after a worker committed its claim.
	require.ErrorIs(t, a.cleanDeviceDeletion(ctx, poison, false), rdb.ErrTenantPurged)
	var count int64
	require.NoError(t, db.Model(&DeviceInstalledComponent{}).Count(&count).Error)
	require.EqualValues(t, 1, count, "the purge fence owns the installed rows")
	_, err = tenantpurge.Sweep(system, admin, plan, e.tenant, old, nil)
	require.NoError(t, err)
	require.ErrorIs(t, db.Take(&deviceDeletionWork{}).Error, gorm.ErrRecordNotFound)
}
