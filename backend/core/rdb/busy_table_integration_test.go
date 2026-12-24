// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package rdb

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// A writer must never stand behind an installer that waits for a vacuum, for a
// transaction that has been open for a long time, or for longer than it has left.
func TestAlterBusyTableDoesNotQueueBehindLongHolders(t *testing.T) {
	pool := advisoryPool(t)
	area := fmt.Sprintf("busy-table-%d", time.Now().UnixNano())
	require.NoError(t, pool.Exec("CREATE SCHEMA "+QuoteIdentifier(area)).Error)
	t.Cleanup(func() { pool.Exec("DROP SCHEMA " + QuoteIdentifier(area) + " CASCADE") })
	createProbeTable(t, pool, area)
	table := QuoteIdentifier(area) + ".probe_rows"
	hold := func(stmt string) *gorm.DB {
		tx := pool.Begin()
		require.NoError(t, tx.Error)
		t.Cleanup(func() { tx.Rollback() })
		require.NoError(t, tx.Exec(stmt).Error)
		return tx
	}
	start := func(limit time.Duration) <-chan error {
		done := make(chan error, 1)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), limit)
			defer cancel()
			done <- AlterBusyTable(ctx, pool, table, func(tx *gorm.DB) error {
				return tx.Exec("ALTER TABLE " + table + " SET (fillfactor = 90)").Error
			})
		}()
		return done
	}
	// A writer that stands behind the installer waits as long as the installer does: a second
	// or more behind a vacuum or a long holder. A refusal that clears within a quarter second
	// is some other short lock on a busy runner, so only a writer that stays refused fails.
	insert := func(id int) {
		deadline := time.Now().Add(250 * time.Millisecond)
		for {
			err := pool.Transaction(func(tx *gorm.DB) error {
				if err := tx.Exec("SET LOCAL lock_timeout = '1ms'").Error; err != nil {
					return err
				}
				return tx.Exec("INSERT INTO "+table+" VALUES (?, 1)", id).Error
			})
			if err == nil {
				return
			}
			require.True(t, IsLockNotAvailable(err) && time.Now().Before(deadline), "a writer waited behind the installer: %v", err)
			time.Sleep(5 * time.Millisecond) // sleep-ok: pacing between attempts of one insert, the condition is the insert itself
		}
	}

	open := pool.Begin()
	require.NoError(t, open.Error)
	err := AlterBusyTable(t.Context(), open, table, func(*gorm.DB) error { return nil })
	require.NoError(t, open.Rollback().Error)
	require.ErrorContains(t, err, "a transaction of its own")

	vacuum := hold("LOCK TABLE " + table + " IN SHARE UPDATE EXCLUSIVE MODE")
	done := start(20 * time.Second)
	require.Eventually(t, func() bool {
		var n int
		return pool.Raw("SELECT count(*) FROM pg_locks WHERE relation = CAST(? AS regclass) AND NOT granted", table).Scan(&n).Error == nil && n == 1
	}, 5*time.Second, 5*time.Millisecond, "the installer did not reach the vacuum's lock")
	insert(2001)
	require.NoError(t, vacuum.Rollback().Error)
	require.NoError(t, <-done)

	// A deadline that lands inside a statement names the table too.
	slow, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	err = AlterBusyTable(slow, pool, table, func(tx *gorm.DB) error { return tx.Exec("SELECT pg_sleep(5)").Error })
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.ErrorContains(t, err, table)

	// refused runs an installation that cannot get its lock in budget, and requires that
	// writers never notice it.
	id := 4000
	refused := func(why string, budget time.Duration) {
		done := start(budget)
		for ; ; id++ {
			select {
			case err := <-done:
				require.ErrorIs(t, err, context.DeadlineExceeded, why)
				require.ErrorContains(t, err, table, why)
				return
			case <-time.After(2 * time.Millisecond):
				insert(id)
			}
		}
	}
	old := hold("INSERT INTO " + table + " VALUES (3000, 1)")
	refused("no wait fits in the time that is left", busyTableQuiet+2*time.Second)
	require.Eventually(t, func() bool {
		var stuck bool
		var busy bool
		return pool.Raw(busyTableHolders, -1, -1, busyTableLongestWait.Seconds(), table).Row().Scan(&busy, &stuck) == nil && stuck
	}, 15*time.Second, 50*time.Millisecond, "the holder never counted as long")
	refused("the holder has been open for too long", busyTableQuiet+6*time.Second)
	require.NoError(t, old.Rollback().Error)
	require.NoError(t, <-start(5*time.Second), "the table is free again")
}

// Transactions that start every second on sessions of their own keep the table held
// without a gap, and each time for longer than the gentle waits last. The installer must
// still get its lock inside its budget, no writer may fail, and none may wait for longer
// than the longest wait.
func TestAlterBusyTableOutlastsStaggeredWriters(t *testing.T) {
	// Only the longest wait outlasts 7 s, with a second to spare. The pod budget has room for
	// two of them, so one slow commit on a loaded machine does not decide the test.
	for hold, budget := range map[time.Duration]time.Duration{2500 * time.Millisecond: 40 * time.Second, 7 * time.Second: startupLockBudget} {
		t.Run(hold.String(), func(t *testing.T) {
			t.Parallel()
			pool := advisoryPool(t)
			conns, err := pool.DB()
			require.NoError(t, err)
			conns.SetMaxOpenConns(24)
			area := fmt.Sprintf("staggered-%d-%d", hold.Milliseconds(), time.Now().UnixNano())
			require.NoError(t, pool.Exec("CREATE SCHEMA "+QuoteIdentifier(area)).Error)
			t.Cleanup(func() { pool.Exec("DROP SCHEMA " + QuoteIdentifier(area) + " CASCADE") })
			createProbeTable(t, pool, area)
			table := QuoteIdentifier(area) + ".probe_rows"

			finish := staggeredWriters(t, pool, table, hold, func(time.Time) {})

			ctx, cancel := context.WithTimeout(context.Background(), budget)
			defer cancel()
			begin := time.Now()
			err = AlterBusyTable(ctx, pool, table, func(tx *gorm.DB) error {
				return tx.Exec("ALTER TABLE " + table + " SET (fillfactor = 90)").Error
			})
			took := time.Since(begin)
			worst, failed := finish()
			t.Logf("altered in %s of %s, longest write %s: %v", took.Round(time.Millisecond), budget, worst.Round(time.Millisecond), err)
			require.NoError(t, err)
			require.NoError(t, failed, "a writer failed")
			require.Less(t, worst, busyTableLongestWait+2*time.Second)
		})
	}
}

// staggeredWriters starts a transaction on table every second and holds each one open for
// hold, then calls beforeCommit. It returns once they overlap. finish stops them and gives the longest insert.
func staggeredWriters(t *testing.T, pool *gorm.DB, table string, hold time.Duration, beforeCommit func(begun time.Time)) (finish func() (time.Duration, error)) {
	t.Helper()
	var wg sync.WaitGroup
	var mu sync.Mutex
	var failed error
	var worst time.Duration
	stop := make(chan struct{})
	halt := sync.OnceFunc(func() { close(stop); wg.Wait() })
	t.Cleanup(halt)
	wg.Go(func() {
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		for id := 5000; ; id++ {
			wg.Go(func() {
				err := pool.Transaction(func(tx *gorm.DB) error {
					begin := time.Now()
					err := tx.Exec("INSERT INTO "+table+" VALUES (?, 1)", id).Error
					mu.Lock()
					worst = max(worst, time.Since(begin))
					mu.Unlock()
					time.Sleep(hold)
					beforeCommit(begin)
					return err
				})
				mu.Lock()
				failed = errors.Join(failed, err)
				mu.Unlock()
			})
			select {
			case <-stop:
				return
			case <-tick.C:
			}
		}
	})
	overlap := int(math.Ceil(hold.Seconds()))
	require.Eventually(t, func() bool {
		var n int
		return pool.Raw("SELECT count(*) FROM pg_locks WHERE relation = CAST(? AS regclass) AND mode = 'RowExclusiveLock' AND granted", table).
			Scan(&n).Error == nil && n >= overlap
	}, 20*time.Second, 20*time.Millisecond, "%d transactions never held the table together", overlap)
	return func() (time.Duration, error) { halt(); return worst, failed }
}

// A loaded machine holds up every commit during the first of the longest waits, so that wait
// fails although each writer is normally done in time. The writers that stood behind it are
// then more than eight seconds old. The next long wait must still start in time to succeed
// within a pod's budget.
func TestAlterBusyTableSurvivesOneSlowSpell(t *testing.T) {
	t.Parallel()
	pool := advisoryPool(t)
	conns, err := pool.DB()
	require.NoError(t, err)
	conns.SetMaxOpenConns(32)
	table := QuoteIdentifier(fmt.Sprintf("slow_spell_%d", time.Now().UnixNano()))
	require.NoError(t, pool.Exec("CREATE TABLE "+table+" (id int, v int)").Error)
	t.Cleanup(func() { pool.Exec("DROP TABLE " + table) })

	var spell atomic.Pointer[time.Time]
	finish := staggeredWriters(t, pool, table, 7*time.Second, func(begun time.Time) {
		if from := spell.Load(); from != nil && begun.Before(*from) {
			time.Sleep(time.Until(from.Add(busyTableLongestWait + 500*time.Millisecond)))
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), startupLockBudget)
	defer cancel()
	var watcher sync.WaitGroup
	longWaits := map[time.Time]bool{}
	watcher.Go(func() {
		for ctx.Err() == nil {
			var since []time.Time
			if pool.WithContext(ctx).Raw("SELECT query_start FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND query LIKE ?",
				fmt.Sprintf("SET LOCAL lock_timeout = %d; LOCK TABLE %s %%", busyTableLongestWait.Milliseconds(), table)).Scan(&since).Error == nil && len(since) == 1 {
				longWaits[since[0]] = true
				now := time.Now()
				spell.CompareAndSwap(nil, &now)
			}
			time.Sleep(20 * time.Millisecond)
		}
	})
	begin := time.Now()
	err = AlterBusyTable(ctx, pool, table, func(tx *gorm.DB) error {
		return tx.Exec("ALTER TABLE " + table + " SET (fillfactor = 90)").Error
	})
	t.Logf("done after %s of %s", time.Since(begin).Round(time.Millisecond), startupLockBudget)
	cancel()
	watcher.Wait()
	worst, failed := finish()
	t.Logf("%d long waits, longest write %s: %v", len(longWaits), worst.Round(time.Millisecond), err)
	require.NoError(t, err)
	require.NoError(t, failed, "a writer failed")
	require.Len(t, longWaits, 2, "the slow spell must fail exactly one long wait")
	require.Less(t, worst, busyTableLongestWait+2*time.Second)
}

// The first table takes about five seconds to drain, and then change needs a table that a
// stuck transaction holds. Writers stand behind the first table all that time, so
// the two waits together must stay inside the longest wait.
func TestAlterBusyTableAttemptSharesOneWait(t *testing.T) {
	t.Parallel()
	pool := advisoryPool(t)
	conns, err := pool.DB()
	require.NoError(t, err)
	conns.SetMaxOpenConns(24)
	area := fmt.Sprintf("shared-wait-%d", time.Now().UnixNano())
	require.NoError(t, pool.Exec("CREATE SCHEMA "+QuoteIdentifier(area)).Error)
	t.Cleanup(func() { pool.Exec("DROP SCHEMA " + QuoteIdentifier(area) + " CASCADE") })
	createProbeTable(t, pool, area)
	table, other := QuoteIdentifier(area)+".probe_rows", QuoteIdentifier(area)+".other_rows"
	require.NoError(t, pool.Exec("CREATE TABLE "+other+" (n int)").Error)
	stuck := pool.Begin()
	require.NoError(t, stuck.Error)
	t.Cleanup(func() { stuck.Rollback() })
	require.NoError(t, stuck.Exec("INSERT INTO "+other+" VALUES (1)").Error)

	finish := staggeredWriters(t, pool, table, 5*time.Second, func(time.Time) {})
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	reached := 0
	err = AlterBusyTable(ctx, pool, table, func(tx *gorm.DB) error {
		reached++
		return tx.Exec("LOCK TABLE " + other + " IN SHARE ROW EXCLUSIVE MODE").Error
	})
	worst, failed := finish()
	t.Logf("change ran %d times, longest write %s: %v", reached, worst.Round(time.Millisecond), err)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Positive(t, reached, "the first table never drained, so the second wait was not tested")
	require.NoError(t, failed, "a writer failed")
	require.Greater(t, worst, 6*time.Second, "no attempt used the longest wait")
	require.Less(t, worst, busyTableLongestWait+2*time.Second)
}

// A writer that stood behind the last attempt is not a long holder because of it. One that
// was open before the attempt is.
func TestBusyTableProbeLeavesOutTheInstallersOwnStall(t *testing.T) {
	db := advisoryPool(t)
	table := QuoteIdentifier(fmt.Sprintf("probe_age_%d", time.Now().UnixNano()))
	require.NoError(t, db.Exec("CREATE TABLE "+table+" (n int)").Error)
	t.Cleanup(func() { db.Exec("DROP TABLE " + table) })
	writer := db.Begin()
	require.NoError(t, writer.Error)
	defer writer.Rollback()
	require.NoError(t, writer.Exec("INSERT INTO "+table+" VALUES (1)").Error)
	require.NoError(t, db.Exec("SELECT pg_sleep(1.1)").Error)
	for _, c := range []struct {
		name         string
		began, ended float64
		stuck        bool
	}{
		{"no attempt yet", -1, -1, true},
		{"began behind an attempt that just ended", 3600, 0.2, false},
		{"began behind an attempt that ended long ago", 3600, 1.05, true},
		{"was open before the attempt", 0.5, 0.2, true},
	} {
		var busy, stuck bool
		require.NoError(t, db.Raw(busyTableHolders, c.began, c.ended, 1.0, table).Row().Scan(&busy, &stuck), c.name)
		require.True(t, busy, c.name)
		require.Equal(t, c.stuck, stuck, c.name)
	}
}

// Every statement of change gets only what the ones before it left. The floor keeps
// PostgreSQL from reading zero as no limit. A savepoint must survive a failed statement.
func TestAlterBusyTableChangeSpendsTheSharedWait(t *testing.T) {
	db := advisoryPool(t)
	table := QuoteIdentifier(fmt.Sprintf("shared_%d", time.Now().UnixNano()))
	require.NoError(t, db.Exec("CREATE TABLE "+table+" (n int)").Error)
	t.Cleanup(func() { db.Exec("DROP TABLE " + table) })
	var waits []int
	require.NoError(t, AlterBusyTable(t.Context(), db, table, func(tx *gorm.DB) error {
		pool, ok := tx.Statement.ConnPool.(*sharedLockWait)
		require.True(t, ok, "change runs outside the shared wait")
		read := func(tx *gorm.DB) {
			var ms int
			require.NoError(t, tx.Raw("SELECT setting::int FROM pg_settings WHERE name='lock_timeout'").Row().Scan(&ms))
			waits = append(waits, ms)
		}
		pool.until = time.Now().Add(2 * time.Second)
		read(tx)
		require.NoError(t, tx.Exec("SELECT pg_sleep(0.5)").Error)
		read(tx)
		require.Error(t, tx.Transaction(func(nested *gorm.DB) error { return nested.Exec("SELECT 1/0").Error }))
		pool.until = time.Now()
		read(tx)
		return tx.Exec("INSERT INTO " + table + " VALUES (1)").Error
	}))
	require.Len(t, waits, 3)
	require.LessOrEqual(t, waits[0], 2000)
	require.LessOrEqual(t, waits[1], waits[0]-450)
	require.Equal(t, int(busyTableFirstWait.Milliseconds()), waits[2])
	var n int
	require.NoError(t, db.Raw("SELECT count(*) FROM "+table).Row().Scan(&n))
	require.Equal(t, 1, n)
}

// While the last relation is busy, every failed attempt must give the
// first one back before sleeping. This also pins the writer order.
func TestAlterBusyTablesReleasesBeforeRetry(t *testing.T) {
	db := advisoryPool(t)
	area := QuoteIdentifier(fmt.Sprintf("busy_pair_%d", time.Now().UnixNano()))
	first, second := area+".z", area+".a"
	require.NoError(t, db.Exec("CREATE SCHEMA "+area+"; CREATE TABLE "+first+" (n int); CREATE TABLE "+second+" (n int)").Error)
	t.Cleanup(func() { db.Exec("DROP SCHEMA " + area + " CASCADE") })
	writer := db.Begin()
	defer writer.Rollback()
	require.NoError(t, writer.Exec("INSERT INTO "+second+" VALUES (1)").Error)
	ctx, cancel := context.WithTimeout(t.Context(), 18*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- AlterBusyTables(ctx, db, ShareRowExclusive, []string{first, second}, func(tx *gorm.DB) error {
			return tx.Exec("INSERT INTO " + first + " VALUES (2)").Error
		})
	}()
	require.Eventually(t, func() bool {
		var queued bool
		return db.Raw(`SELECT EXISTS (SELECT FROM pg_locks h JOIN pg_locks w USING(pid,database,mode)
   WHERE h.database=(SELECT oid FROM pg_database WHERE datname=current_database())
   AND h.relation=?::regclass AND w.relation=?::regclass AND h.granted AND NOT w.granted AND h.mode='ShareRowExclusiveLock')`, first, second).Row().Scan(&queued) == nil && queued
	}, 6*time.Second, 5*time.Millisecond)
	require.Eventually(t, func() bool {
		var released bool
		return db.Raw(`SELECT NOT EXISTS(SELECT FROM pg_locks WHERE database=(SELECT oid FROM pg_database WHERE datname=current_database())
   AND relation=?::regclass)`, first).Row().Scan(&released) == nil && released
	}, time.Second, 5*time.Millisecond)
	require.NoError(t, writer.Commit().Error)
	require.NoError(t, <-done)
	var n int
	require.NoError(t, db.Raw("SELECT n FROM "+first).Row().Scan(&n))
	require.Equal(t, 2, n)
}

// Both entry points draw from one balance. Neither a slow change nor
// time between calls can exhaust it. A blocked relation can.
func TestAlterBusyTablesShareOnlyLockTime(t *testing.T) {
	db := advisoryPool(t)
	area := QuoteIdentifier(fmt.Sprintf("budget_%d", time.Now().UnixNano()))
	table := area + ".items"
	require.NoError(t, db.Exec("CREATE SCHEMA "+area+"; CREATE TABLE "+table+" (n int)").Error)
	t.Cleanup(func() { db.Exec("DROP SCHEMA " + area + " CASCADE") })
	ctx := WithMigrationLockBudget(t.Context(), time.Second)
	require.NoError(t, AlterBusyTable(ctx, db, table, func(tx *gorm.DB) error {
		return tx.Exec("SELECT pg_sleep(1.2)").Error
	}))
	require.NoError(t, AlterBusyTable(ctx, db, table, func(*gorm.DB) error { return nil }))
	held := db.Begin()
	defer held.Rollback()
	require.NoError(t, held.Exec("SELECT * FROM "+table).Error)
	change := func(tx *gorm.DB) error { return tx.Exec("INSERT INTO " + table + " VALUES (1)").Error }
	require.ErrorIs(t, AlterBusyTables(ctx, db, AccessExclusive, []string{table}, change), context.DeadlineExceeded)
	require.NoError(t, held.Rollback().Error)
	require.ErrorIs(t, AlterBusyTable(ctx, db, table, change), context.DeadlineExceeded)
}

// The alarm-cycle FK cutover protects alarms first. A tenant purge can
// already be deleting owners and still need to delete alarms.
func TestAlterBusyTableAlarmCyclePurge(t *testing.T) {
	db := advisoryPool(t)
	area := QuoteIdentifier(fmt.Sprintf("alarm_purge_%d", time.Now().UnixNano()))
	alarms, owners := area+".alarms", area+".alarm_cycle_owners"
	require.NoError(t, db.Exec("CREATE SCHEMA "+area+"; CREATE TABLE "+alarms+
		" (tenant_id varchar, id bigint, PRIMARY KEY (tenant_id,id)); CREATE TABLE "+owners+
		" (tenant_id varchar, live_alarm_id bigint)").Error)
	t.Cleanup(func() { db.Exec("DROP SCHEMA " + area + " CASCADE") })
	purge := db.Begin()
	defer purge.Rollback()
	require.NoError(t, purge.Exec("DELETE FROM "+owners+" WHERE tenant_id='old'").Error)

	ctx, cancel := context.WithTimeout(WithMigrationLockBudget(t.Context(), 75*time.Second), 45*time.Second)
	defer cancel()
	first := make(chan error, 1)
	done := make(chan error, 1)
	var waits []int
	go func() {
		done <- AlterBusyTable(ctx, db, alarms, func(tx *gorm.DB) error {
			var ms int
			if err := tx.Raw("SELECT setting::int FROM pg_settings WHERE name='lock_timeout'").Row().Scan(&ms); err != nil {
				return err
			}
			waits = append(waits, ms)
			err := tx.Exec("ALTER TABLE " + owners +
				" ADD CONSTRAINT fk_alarm_cycle_owner_alarm FOREIGN KEY (tenant_id, live_alarm_id) REFERENCES " +
				alarms + "(tenant_id, id) NOT VALID").Error
			if len(waits) == 1 {
				first <- err
			}
			return err
		})
	}()
	select {
	case err := <-first:
		require.True(t, IsLockNotAvailable(err), "expected owner lock timeout, got %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("FK never timed out behind purge")
	}
	require.NoError(t, purge.Exec("DELETE FROM "+alarms+" WHERE tenant_id='old'").Error)
	require.NoError(t, purge.Commit().Error)
	require.NoError(t, <-done, "FK must retry after the purge commits")
	require.GreaterOrEqual(t, len(waits), 2)
	require.Equal(t, int(busyTableFirstWait.Milliseconds()), waits[0])
	require.GreaterOrEqual(t, waits[1], waits[0])
	require.NoError(t, db.Exec("ALTER TABLE "+owners+" VALIDATE CONSTRAINT fk_alarm_cycle_owner_alarm").Error)
}

// Inject the server's deadlock code after a write. Only the successful
// attempt may persist, and a different SQLSTATE must escape immediately.
func TestAlterBusyTableCallbackRollback(t *testing.T) {
	db := advisoryPool(t)
	table := QuoteIdentifier(fmt.Sprintf("callback_%d", time.Now().UnixNano()))
	require.NoError(t, db.Exec("CREATE TABLE "+table+" (n int)").Error)
	t.Cleanup(func() { db.Exec("DROP TABLE " + table) })
	attempts := 0
	err := AlterBusyTable(WithMigrationLockBudget(t.Context(), 3*time.Second), db, table, func(tx *gorm.DB) error {
		attempts++
		if err := tx.Exec("INSERT INTO "+table+" VALUES (?)", attempts).Error; err != nil {
			return err
		}
		if attempts == 1 {
			return tx.Exec("DO $$ BEGIN RAISE deadlock_detected; END $$").Error
		}
		return nil
	})
	require.NoError(t, err)
	var rows []int
	require.NoError(t, db.Raw("SELECT n FROM "+table).Scan(&rows).Error)
	require.Equal(t, []int{2}, rows)

	attempts = 0
	ctx := WithMigrationLockBudget(t.Context(), time.Second)
	err = AlterBusyTable(ctx, db, table, func(tx *gorm.DB) error {
		attempts++
		return tx.Exec("DO $$ BEGIN RAISE check_violation; END $$").Error
	})
	require.Equal(t, "23514", SQLState(err))
	require.Equal(t, 1, attempts)

	// A failed callback consumes the balance, even if it was the last
	// attempt. The next caller must not get the time back.
	err = AlterBusyTable(ctx, db, table, func(tx *gorm.DB) error {
		return tx.Exec("DO $$ BEGIN RAISE lock_not_available; END $$").Error
	})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.True(t, IsLockNotAvailable(err))
	require.ErrorIs(t, AlterBusyTable(ctx, db, table, func(*gorm.DB) error { return nil }), context.DeadlineExceeded)
}
