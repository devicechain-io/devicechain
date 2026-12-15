// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package schema

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestFleetExecutionV2PostgresReplayLocksHeaderBeforeLines(t *testing.T) {
	db := fleetExecutionV2Postgres(t)
	require.NoError(t, insertOp(db, "old-retention", "READY"))
	require.NoError(t, insertLn(db, 1, 1, "NULL", "PLANNED"))
	require.NoError(t, NewFleetExecutionV2Schema().Migrate(db))

	replay, pid, resume := pauseFleetExecutionV2PostgresMigration(t, db, func(statement string) bool {
		return strings.HasPrefix(statement, "LOCK TABLE ")
	})
	retention := db.WithContext(t.Context()).Begin()
	require.NoError(t, retention.Error)
	t.Cleanup(func() { _ = retention.Rollback().Error })
	updated := retention.Exec(`UPDATE fleet_operations SET pause_reason = 'RETENTION' WHERE id = 1`)
	require.NoError(t, updated.Error)
	require.EqualValues(t, 1, updated.RowsAffected)

	resume()
	wait := waitForFleetExecutionV2PostgresRelationLock(t, db, replay, pid)
	require.Equal(t, "fleet_operations", wait.Relation)
	require.Equal(t, "ShareRowExclusiveLock", wait.Mode)
	var linesHeld bool
	require.NoError(t, db.WithContext(t.Context()).Raw(`SELECT EXISTS (
SELECT 1 FROM pg_locks WHERE pid = ? AND relation = 'fleet_operation_lines'::regclass AND granted
)`, pid).Scan(&linesHeld).Error)
	require.False(t, linesHeld, "replay holds a line lock while waiting for the header")

	deleted := retention.Exec(`DELETE FROM fleet_operation_lines WHERE operation_id = 1`)
	require.NoError(t, deleted.Error)
	require.EqualValues(t, 1, deleted.RowsAffected)
	require.NoError(t, retention.Commit().Error)
	<-replay.done
	require.NoError(t, replay.err)
}

func TestFleetExecutionV2PostgresBackfillAllowsOldReadsAndQueuesWrites(t *testing.T) {
	db := fleetExecutionV2Postgres(t)
	require.NoError(t, insertOp(db, "old-shape", "READY"))
	require.NoError(t, insertLn(db, 1, 1, "NULL", "PLANNED"))
	migration, _, resume := pauseFleetExecutionV2PostgresMigration(t, db, isFleetExecutionV2Backfill)

	require.NoError(t, db.WithContext(t.Context()).Transaction(func(reader *gorm.DB) error {
		// Fail immediately if expansion still holds an ACCESS EXCLUSIVE lock.
		require.NoError(t, reader.Exec(`LOCK TABLE fleet_operations, fleet_operation_lines IN ACCESS SHARE MODE NOWAIT`).Error)
		var token, posting string
		require.NoError(t, reader.Raw(`SELECT token FROM fleet_operations WHERE id = 1`).Scan(&token).Error)
		require.NoError(t, reader.Raw(`SELECT posting FROM fleet_operation_lines WHERE operation_id = 1 AND ordinal = 1`).Scan(&posting).Error)
		require.Equal(t, "old-shape", token)
		require.Equal(t, "PLANNED", posting)
		return nil
	}))

	writer := db.WithContext(t.Context()).Begin()
	require.NoError(t, writer.Error)
	t.Cleanup(func() { _ = writer.Rollback().Error })
	var pid int
	require.NoError(t, writer.Raw(`SELECT pg_backend_pid()`).Scan(&pid).Error)
	write := startFleetExecutionV2PostgresTask(t, func(ctx context.Context) error {
		return writer.WithContext(ctx).Exec(`UPDATE fleet_operation_lines SET code = 'OLD_WRITE' WHERE operation_id = 1 AND ordinal = 1`).Error
	})
	wait := waitForFleetExecutionV2PostgresRelationLock(t, db, write, pid)
	require.Equal(t, "fleet_operation_lines", wait.Relation)
	require.Equal(t, "RowExclusiveLock", wait.Mode)

	resume()
	<-migration.done
	require.NoError(t, migration.err)
	<-write.done
	require.NoError(t, write.err)
	require.NoError(t, writer.Commit().Error)
	var code string
	require.NoError(t, db.Raw(`SELECT code FROM fleet_operation_lines WHERE operation_id = 1 AND ordinal = 1`).Scan(&code).Error)
	require.Equal(t, "OLD_WRITE", code)
}

func TestFleetExecutionV2PostgresBackfillFailureRollsBackPhaseTwo(t *testing.T) {
	db := fleetExecutionV2Postgres(t)
	want := seedFleetExecutionV2History(t, db)
	interrupted := errors.New("injected backfill failure")
	const callback = "test:interrupt_fleet_execution_backfill"
	// Interrupt after the INSERT so the rollback must undo both data and DDL.
	var inserted int64
	require.NoError(t, db.Callback().Raw().After("gorm:raw").Register(callback, func(tx *gorm.DB) {
		if tx.Error == nil && isFleetExecutionV2Backfill(tx.Statement.SQL.String()) {
			inserted = tx.RowsAffected
			_ = tx.AddError(interrupted)
		}
	}))
	migration := NewFleetExecutionV2Schema()
	require.ErrorIs(t, migration.Migrate(db), interrupted)
	require.NoError(t, db.Callback().Raw().Remove(callback))
	require.EqualValues(t, 1, inserted, "one historical operation backfilled before interruption")

	require.True(t, db.Migrator().HasColumn(&fleetExecutionV2Header{}, "active_wave"))
	require.True(t, db.Migrator().HasColumn(&fleetExecutionV2Line{}, "image_version"))
	require.True(t, db.Migrator().HasColumn(&fleetExecutionV2Line{}, "wave_no"))
	require.True(t, db.Migrator().HasTable(&fleetExecutionV2Counter{}))
	require.True(t, db.Migrator().HasTable(&fleetExecutionV2Wave{}))
	require.False(t, db.Migrator().HasIndex(&fleetExecutionV2Line{}, "ix_fleet_lines_wave_due"))
	var counters int64
	require.NoError(t, db.Model(&fleetExecutionV2Counter{}).Count(&counters).Error)
	require.Zero(t, counters)

	// The header trigger commits separately, before the line triggers and backfill.
	triggers := func(table string) []string {
		t.Helper()
		var names []string
		require.NoError(t, db.Raw(`SELECT tgname::text FROM pg_trigger
WHERE NOT tgisinternal AND tgrelid = ?::regclass ORDER BY tgname`, table).Scan(&names).Error)
		return names
	}
	require.Equal(t, []string{"dc_fleet_counts_drop_header"}, triggers("fleet_operations"))
	require.Empty(t, triggers("fleet_operation_lines"))

	require.NoError(t, migration.Migrate(db))
	require.True(t, db.Migrator().HasIndex(&fleetExecutionV2Line{}, "ix_fleet_lines_wave_due"))
	require.Equal(t, []string{"dc_fleet_counts_drop_header"}, triggers("fleet_operations"))
	require.Equal(t, []string{"dc_fleet_counts_delete", "dc_fleet_counts_insert", "dc_fleet_counts_update"}, triggers("fleet_operation_lines"))
	require.Equal(t, want, readFleetExecutionV2Counter(t, db, "acme", 1).Buckets)
}

func isFleetExecutionV2Backfill(statement string) bool {
	return statement == fleetExecutionV2Backfill
}

type fleetExecutionV2PostgresTask struct {
	done chan struct{}
	err  error // Read only after done closes.
}

func startFleetExecutionV2PostgresTask(t *testing.T, run func(context.Context) error) *fleetExecutionV2PostgresTask {
	t.Helper()
	task := &fleetExecutionV2PostgresTask{done: make(chan struct{})}
	ctx := t.Context()
	go func() {
		defer close(task.done)
		task.err = run(ctx)
	}()
	t.Cleanup(func() { <-task.done })
	return task
}

func pauseFleetExecutionV2PostgresMigration(t *testing.T, db *gorm.DB, match func(string) bool) (*fleetExecutionV2PostgresTask, int, func()) {
	t.Helper()
	ready := make(chan int, 1)
	resume := make(chan struct{})
	var once sync.Once
	const callback = "test:pause_fleet_execution_migration"
	require.NoError(t, db.Callback().Raw().Before("gorm:raw").Register(callback, func(tx *gorm.DB) {
		if !match(tx.Statement.SQL.String()) {
			return
		}
		once.Do(func() {
			ctx := tx.Statement.Context
			var pid int
			if err := tx.Statement.ConnPool.QueryRowContext(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
				_ = tx.AddError(err)
				return
			}
			ready <- pid
			select {
			case <-resume:
			case <-ctx.Done():
				_ = tx.AddError(ctx.Err())
			}
		})
	}))
	t.Cleanup(func() { require.NoError(t, db.Callback().Raw().Remove(callback)) })
	task := startFleetExecutionV2PostgresTask(t, func(ctx context.Context) error {
		return NewFleetExecutionV2Schema().Migrate(db.WithContext(ctx))
	})
	var pid int
	select {
	case pid = <-ready:
	case <-task.done:
		require.FailNowf(t, "migration exited before the pause", "migration error: %v", task.err)
	}
	return task, pid, func() { close(resume) }
}

type fleetExecutionV2PostgresRelationLock struct {
	Relation string
	Mode     string
}

func waitForFleetExecutionV2PostgresRelationLock(t *testing.T, db *gorm.DB, task *fleetExecutionV2PostgresTask, pid int) fleetExecutionV2PostgresRelationLock {
	t.Helper()
	for {
		var lock fleetExecutionV2PostgresRelationLock
		result := db.WithContext(t.Context()).Raw(`SELECT relation::regclass::text AS relation, mode FROM pg_locks
WHERE pid = ? AND locktype = 'relation' AND NOT granted`, pid).Scan(&lock)
		require.NoError(t, result.Error)
		if result.RowsAffected != 0 {
			return lock
		}
		select {
		case <-task.done:
			require.FailNowf(t, "statement exited before waiting on a relation lock", "statement error: %v", task.err)
		default:
		}
	}
}
