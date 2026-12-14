// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package schema

import (
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// An older pod's writer holds a lock on one fleet table and is about to take the other while a
// migration runs. Live writers take the header and the lines in both orders, so a migration
// transaction that locked both tables would close a cycle with one of them: PostgreSQL aborts one
// side with 40P01. Each case parks the writer where the migration has to wait for it, lets the
// migration block, and then finishes the writer; both must succeed.
//
// The cases are the writers a rolling upgrade overlaps: create step two (reads the header, inserts
// lines, then sets the header READY), retention (locks the header row, deletes lines, then
// updates the header), and a tenant purge (deletes the lines, then the headers, holding no
// header lock until then; it is the case that catches a column expansion locking both tables).
// Each runs against the first application and against a replay, since a replay re-takes every
// lock with the columns already present. One more case exists only on a replay, once counters
// exist: a purge planned by an older build walks the catalog alphabetically and deletes the
// counters before the lines, so the backfill must not wait for a counter row it deleted.
func TestFleetExecutionV2PostgresLockOrder(t *testing.T) {
	type writer struct {
		hold       func(tx *gorm.DB) error // the statements before the migration starts
		finish     func(tx *gorm.DB) error // the statement that takes the second table
		replayOnly bool
		// The migration must complete while the writer still holds its first lock: a migration
		// that merely waits there would close the cycle once the writer takes the second table.
		finishesFirst bool
	}
	writers := map[string]writer{
		"create": {
			hold: func(tx *gorm.DB) error {
				var dispatch string
				if err := tx.Raw(`SELECT dispatch FROM fleet_operations WHERE id = 1`).Scan(&dispatch).Error; err != nil {
					return err
				}
				return insertLn(tx, 1, 2, "NULL", "PLANNED")
			},
			finish: func(tx *gorm.DB) error {
				return tx.Exec(`UPDATE fleet_operations SET dispatch = 'READY' WHERE id = 1`).Error
			},
		},
		"retention": {
			hold: func(tx *gorm.DB) error {
				var id int64
				if err := tx.Raw(`SELECT id FROM fleet_operations WHERE id = 1 FOR UPDATE`).Scan(&id).Error; err != nil {
					return err
				}
				return tx.Exec(`DELETE FROM fleet_operation_lines WHERE operation_id = 1 AND ordinal = 1`).Error
			},
			finish: func(tx *gorm.DB) error {
				return tx.Exec(`UPDATE fleet_operations SET name = 'retained' WHERE id = 1`).Error
			},
		},
		// A tenant purge walks its tables in catalog order: the lines before the headers.
		"purge": {
			hold: func(tx *gorm.DB) error {
				return tx.Exec(`DELETE FROM fleet_operation_lines WHERE tenant_id = 'acme'`).Error
			},
			finish: func(tx *gorm.DB) error {
				return tx.Exec(`DELETE FROM fleet_operations WHERE tenant_id = 'acme'`).Error
			},
		},
		"purge-counters-first": {
			hold: func(tx *gorm.DB) error {
				res := tx.Exec(`DELETE FROM fleet_operation_counters WHERE tenant_id = 'acme'`)
				if res.Error == nil && res.RowsAffected != 1 {
					return fmt.Errorf("the purge deleted %d counter rows, want the 1 the first run wrote", res.RowsAffected)
				}
				return res.Error
			},
			finish: func(tx *gorm.DB) error {
				if err := tx.Exec(`DELETE FROM fleet_operation_lines WHERE tenant_id = 'acme'`).Error; err != nil {
					return err
				}
				return tx.Exec(`DELETE FROM fleet_operations WHERE tenant_id = 'acme'`).Error
			},
			replayOnly:    true,
			finishesFirst: true,
		},
	}
	for name, w := range writers {
		for _, replay := range []bool{false, true} {
			name, w, replay := name, w, replay
			if w.replayOnly && !replay {
				continue
			}
			t.Run(fmt.Sprintf("%s/replay=%v", name, replay), func(t *testing.T) {
				db := fleetExecutionV2Postgres(t)
				// Protocol 2, so the backfill and the triggers have lines to count.
				require.NoError(t, db.Exec(fmt.Sprintf(protocolInsert, "op", "2")).Error)
				require.NoError(t, insertLn(db, 1, 1, "NULL", "PLANNED"))
				require.NoError(t, insertLn(db, 1, 3, "NULL", "PLANNED"))
				require.NoError(t, NewFleetServerAppliedSchema().Migrate(db))
				run := func() error { return NewFleetExecutionV2Schema().Migrate(db) }
				if replay {
					require.NoError(t, run())
				}
				requireMigrationOutlivesWriter(t, db, w.hold, w.finish, run, w.finishesFirst)
			})
		}
	}
}

func requireMigrationOutlivesWriter(t *testing.T, db *gorm.DB, hold, finish func(*gorm.DB) error, migrate func() error, finishesFirst bool) {
	t.Helper()
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	var pid int
	require.NoError(t, tx.Raw(`SELECT pg_backend_pid()`).Scan(&pid).Error)
	require.NoError(t, hold(tx))

	done := make(chan error, 1)
	var finished atomic.Bool
	go func() {
		err := migrate()
		finished.Store(true)
		done <- err
	}()
	// The migration either waits for the writer or, needing nothing the writer holds, finishes.
	require.Eventually(t, func() bool {
		var blocked int64
		err := db.Raw(`SELECT count(*) FROM pg_stat_activity WHERE ? = ANY(pg_blocking_pids(pid))`, pid).Scan(&blocked).Error
		return finished.Load() || (err == nil && blocked > 0)
	}, 10*time.Second, 10*time.Millisecond, "the migration neither waited for the writer nor finished")
	if finishesFirst {
		require.Eventually(t, finished.Load, 10*time.Second, 10*time.Millisecond,
			"the migration must finish while the writer still holds its first lock")
	}

	writeErr := finish(tx)
	if writeErr == nil {
		writeErr = tx.Commit().Error
	} else {
		_ = tx.Rollback()
	}
	select {
	case err := <-done:
		require.NoError(t, err, "the migration must not be the deadlock victim")
	case <-time.After(30 * time.Second):
		t.Fatal("the migration did not finish after the writer committed")
	}
	require.NoError(t, writeErr, "the older writer must not be the deadlock victim")
	var header int64
	require.NoError(t, db.Table("fleet_operations").Where("id = 1").Count(&header).Error)
	if header != 0 {
		checkFleetExecutionV2Recount(t, db, 1)
	}
}

// The settlement check is swapped NOT VALID and validated afterwards, in a statement of its own,
// so the ACCESS EXCLUSIVE lock covers no scan of the journal. The end state is a validated check
// that admits SERVER_APPLIED and still refuses what it refused before, on a first run and a replay.
func TestFleetServerAppliedValidatesOutsideTheSwap(t *testing.T) {
	db := fleetExecutionV2Postgres(t)
	require.NoError(t, insertOp(db, "op", "READY"))
	var statements []string
	require.NoError(t, db.Callback().Raw().Before("gorm:raw").Register("record_ddl", func(tx *gorm.DB) {
		statements = append(statements, tx.Statement.SQL.String())
	}))
	defer func() { require.NoError(t, db.Callback().Raw().Remove("record_ddl")) }()
	for range 2 {
		statements = nil
		require.NoError(t, NewFleetServerAppliedSchema().Migrate(db))
		require.Len(t, statements, 2)
		require.Contains(t, statements[0], "NOT VALID")
		require.NotContains(t, statements[0], "VALIDATE")
		require.Contains(t, statements[1], "VALIDATE CONSTRAINT chk_fleet_operation_lines_settlement")
		var validated bool
		require.NoError(t, db.Raw(`SELECT convalidated FROM pg_constraint WHERE conname = 'chk_fleet_operation_lines_settlement'`).Scan(&validated).Error)
		require.True(t, validated)
	}
	attempt := func(ordinal int, posting, verdict string) error {
		return db.Exec(fmt.Sprintf(insertLine, ", settlement", 1, ordinal, "1", posting, ", '"+verdict+"'")).Error
	}
	require.NoError(t, attempt(1, "POSTED", "SERVER_APPLIED"))
	require.Error(t, attempt(2, "PLANNED", "SERVER_APPLIED"))
	require.Error(t, attempt(3, "POSTED", "NOT_A_VERDICT"))
}
