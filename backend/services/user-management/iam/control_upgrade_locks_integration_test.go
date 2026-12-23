// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package iam

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-user-management/schema"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestClaimsV20PlacementBusyMigration(t *testing.T) {
	_, db, _ := claimsStore(t, true)
	require.NoError(t, db.Exec("INSERT INTO iam_partition_config (id,p) VALUES (1,1)").Error)
	require.NoError(t, db.Exec("INSERT INTO iam_vpartition_assignments (vpartition) VALUES (0)").Error)
	m := schema.NewControlPlacementIntervals()
	interrupted := errors.New("interrupt between placement guards")
	require.NoError(t, db.Callback().Raw().After("gorm:raw").Register("test:interrupt_placement", func(tx *gorm.DB) {
		if strings.Contains(tx.Statement.SQL.String(), "ENABLE ALWAYS TRIGGER guard_control_placement_assignment") {
			tx.AddError(interrupted)
		}
	}))
	err := m.Migrate(db)
	require.NoError(t, db.Callback().Raw().Remove("test:interrupt_placement"))
	require.ErrorIs(t, err, interrupted)
	// The table is created and committed before any lock on an existing table, so it
	// survives the interruption; the guards, installed afterwards, do not.
	require.True(t, db.Migrator().HasTable("iam_control_placement_intervals"))
	var installed int
	require.NoError(t, db.Raw(`SELECT count(*) FROM pg_trigger WHERE tgenabled='A'
		AND tgname IN ('guard_control_placement_assignment','guard_control_placement_override')`).Scan(&installed).Error)
	require.Zero(t, installed)

	writer := db.Begin()
	require.NoError(t, writer.Error)
	defer writer.Rollback()
	require.NoError(t, legacyMove(writer, "UPDATE iam_vpartition_assignments SET shard_group=1 WHERE vpartition=0"))
	t.Run("exhausted budget", func(t *testing.T) {
		err := m.Migrate(db.WithContext(rdb.WithMigrationLockBudget(db.Statement.Context, 300*time.Millisecond)))
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.True(t, db.Migrator().HasTable("iam_control_placement_intervals"))
	})

	// One ordinary writer outlasts three 200 ms attempts plus both backoffs.
	done := make(chan error, 1)
	go func() {
		done <- m.Migrate(db.WithContext(rdb.WithMigrationLockBudget(db.Statement.Context, 8*time.Second)))
	}()
	select {
	case err := <-done:
		t.Fatalf("migration returned before the writer committed: %v", err)
	case <-time.After(2 * time.Second):
	}
	require.NoError(t, writer.Commit().Error)
	require.NoError(t, <-done)
	// A lost marker can be replayed while an old reader holds both tables.
	reader := db.Begin()
	require.NoError(t, reader.Error)
	defer reader.Rollback()
	require.NoError(t, reader.Exec("SELECT 1 FROM iam_vpartition_assignments, iam_tenant_vpartition_overrides").Error)
	require.NoError(t, m.Migrate(db.WithContext(rdb.WithMigrationLockBudget(db.Statement.Context, 3*time.Second))))
	var guards int
	require.NoError(t, db.Raw(`SELECT count(*) FROM pg_trigger WHERE tgenabled='A'
		AND tgname IN ('guard_control_placement_assignment','guard_control_placement_override')`).Scan(&guards).Error)
	require.Equal(t, 2, guards)
}

func TestClaimsV20PolicyValidationReplay(t *testing.T) {
	_, db, _ := claimsStore(t, true)
	m := schema.NewControlPolicyV20()
	interrupted := errors.New("interrupt validation before commit")
	var writeErr error
	require.NoError(t, db.Callback().Raw().After("gorm:raw").Register("test:interrupt_validation", func(tx *gorm.DB) {
		if tx.Error == nil && strings.Contains(tx.Statement.SQL.String(), "VALIDATE CONSTRAINT") {
			// PostgreSQL holds the scan's locks through commit. A v1.18 insert
			// on a second connection must still finish while they are held.
			writeErr = db.Transaction(func(old *gorm.DB) error {
				if err := old.Exec("SET LOCAL lock_timeout = '500ms'").Error; err != nil {
					return err
				}
				return v118InstancePolicy(old)
			})
			tx.AddError(interrupted)
		}
	}))
	err := m.Migrate(db)
	require.NoError(t, db.Callback().Raw().Remove("test:interrupt_validation"))
	require.ErrorIs(t, err, interrupted)
	require.NoError(t, writeErr)
	validated := func() bool {
		var valid bool
		require.NoError(t, db.Raw(`SELECT convalidated FROM pg_constraint
			WHERE conrelid='iam_control_admission_policy_revisions'::regclass
			AND conname='iam_control_admission_policy_revisions_requested_check'`).Row().Scan(&valid))
		return valid
	}
	require.False(t, validated())
	require.Equal(t, "23514", rdb.SQLState(db.Exec(`INSERT INTO iam_control_admission_policy_revisions
		VALUES ('',2,'INHERIT','a','r',clock_timestamp())`).Error))
	require.NoError(t, m.Migrate(db))
	require.True(t, validated())
	require.NoError(t, m.Migrate(db))
}

// Validation takes a second table lock after the budgeted install has committed. A
// maintenance session that holds a conflicting lock must fail the migration within the
// lock timeout, and a replay must finish once it is gone.
func TestClaimsV20PolicyValidationLockWaitIsBounded(t *testing.T) {
	_, db, _ := claimsStore(t, true)
	m := schema.NewControlPolicyV20()
	var holder *gorm.DB
	require.NoError(t, db.Callback().Raw().Before("gorm:raw").Register("test:hold_validation_lock", func(tx *gorm.DB) {
		if holder == nil && tx.Error == nil && strings.Contains(tx.Statement.SQL.String(), "VALIDATE CONSTRAINT") {
			holder = db.Session(&gorm.Session{NewDB: true}).Begin()
			// SHARE UPDATE EXCLUSIVE conflicts with itself, so validation must queue.
			tx.AddError(holder.Exec("LOCK TABLE iam_control_admission_policy_revisions IN SHARE UPDATE EXCLUSIVE MODE").Error)
		}
	}))
	err := m.Migrate(db)
	require.NoError(t, db.Callback().Raw().Remove("test:hold_validation_lock"))
	require.NotNil(t, holder)
	require.NoError(t, holder.Rollback().Error)
	require.Error(t, err)
	require.Equal(t, "55P03", rdb.SQLState(err), "validation did not fail with lock_not_available: %v", err)
	require.NoError(t, m.Migrate(db))
	var valid bool
	require.NoError(t, db.Raw(`SELECT convalidated FROM pg_constraint
		WHERE conrelid='iam_control_admission_policy_revisions'::regclass
		AND conname='iam_control_admission_policy_revisions_requested_check'`).Row().Scan(&valid))
	require.True(t, valid)
}
