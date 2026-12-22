// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package rdb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// A concurrent index build waits for every transaction in the database with an older snapshot.
// These tests start one, under the migration lock, while a second migrator waits for that lock,
// and require the build — and both starts — to finish within a bound. Before the waiter polled,
// the waiter's blocking pg_advisory_lock was such a transaction: the build waited for the
// waiter, the waiter for the lock the builder's pod held on another connection, and nothing
// ever finished. Every wait below is bounded, so a regression fails here and never hangs CI.

// concurrentIndexBound is how long a start that builds a small index may take. A deadlock never
// finishes, so any bound well above the honest run time tells the two apart.
const concurrentIndexBound = 12 * time.Second

func concurrentIndexContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), concurrentIndexBound)
	t.Cleanup(cancel)
	return ctx
}

// concurrentIndexMigration builds an index CONCURRENTLY, as the device-management chain does,
// once the test closes release. entered is closed when the first migrator is inside the lock.
func concurrentIndexMigration(ctx context.Context, area string, entered, release chan struct{}) func(*gorm.DB) error {
	var once sync.Once
	return func(tx *gorm.DB) error {
		once.Do(func() { close(entered) })
		select {
		case <-release:
		case <-ctx.Done():
			return ctx.Err()
		}
		return tx.Exec(fmt.Sprintf(`CREATE INDEX CONCURRENTLY IF NOT EXISTS ix_probe ON %q.probe_rows (v)`, area)).Error
	}
}

func createProbeTable(t *testing.T, observer *gorm.DB, area string) {
	t.Helper()
	require.NoError(t, observer.Exec(fmt.Sprintf(`CREATE TABLE %q.probe_rows (id integer PRIMARY KEY, v integer)`, area)).Error)
	require.NoError(t, observer.Exec(fmt.Sprintf(`INSERT INTO %q.probe_rows SELECT g, g FROM generate_series(1, 1000) g`, area)).Error)
}

func requireValidProbeIndex(t *testing.T, observer *gorm.DB, area string) {
	t.Helper()
	var valid sql.NullBool
	require.NoError(t, observer.Raw(`SELECT i.indisvalid FROM pg_index i JOIN pg_class c ON c.oid = i.indexrelid
 JOIN pg_namespace n ON n.oid = c.relnamespace WHERE n.nspname = ? AND c.relname = 'ix_probe'`, area).Scan(&valid).Error)
	require.True(t, valid.Valid && valid.Bool, "the concurrent index must exist and be valid")
}

// doneWithin waits for a worker for at most bound past the test's own deadline. The workers'
// contexts end at concurrentIndexBound, so a deadlocked pair returns errors here, not a hang.
func doneWithin(t *testing.T, done <-chan advisoryResult, what string) advisoryResult {
	t.Helper()
	select {
	case r := <-done:
		return r
	case <-time.After(concurrentIndexBound + 5*time.Second):
		t.Fatalf("%s did not return, even after its context ended", what)
		return advisoryResult{}
	}
}

// pinnedConn is one session of its own, for playing a migrator from an earlier release by hand.
func pinnedConn(t *testing.T) *sql.Conn {
	t.Helper()
	pool, err := advisoryPool(t).DB()
	require.NoError(t, err)
	conn, err := pool.Conn(context.Background())
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

// awaitLockAttempt waits until a session other than the lock's holder is trying to take key:
// queued in pg_locks (a blocking pg_advisory_lock) or polling (its last statement was
// pg_try_advisory_lock). Either shape counts, so the same test reproduces the hang on the
// pre-fix code and passes on the fix, and never starts a build before the waiter exists.
func awaitLockAttempt(t *testing.T, observer *gorm.DB, key int64) {
	t.Helper()
	require.Eventually(t, func() bool {
		var n int64
		err := observer.Raw(`SELECT count(*) FROM pg_stat_activity a
 WHERE a.datname = current_database() AND a.pid <> pg_backend_pid()
 AND a.pid NOT IN (SELECT pid FROM pg_locks WHERE locktype = 'advisory' AND objsubid = 1 AND granted
   AND classid::bigint = ((?::bigint >> 32) & 4294967295) AND objid::bigint = (?::bigint & 4294967295))
 AND (a.query = 'SELECT pg_try_advisory_lock($1)' OR a.pid IN (SELECT pid FROM pg_locks
   WHERE locktype = 'advisory' AND objsubid = 1 AND NOT granted
   AND classid::bigint = ((?::bigint >> 32) & 4294967295) AND objid::bigint = (?::bigint & 4294967295)))`,
			key, key, key, key).Scan(&n).Error
		return err == nil && n > 0
	}, 10*time.Second, 10*time.Millisecond, "the second migrator never tried to take the lock")
}

// Two migrators of this release start together and the chain builds an index concurrently: the
// production startup path end to end (ExecuteInitialize, the migration lock, gormigrate).
func TestMigrationStartupConcurrentIndexBuildWithWaitingPeer(t *testing.T) {
	ctx := concurrentIndexContext(t)
	entered, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })
	var area string
	a, b, observer, key, area := advisoryStartup(t, func(tx *gorm.DB) error {
		return concurrentIndexMigration(ctx, area, entered, release)(tx)
	})
	createProbeTable(t, observer, area)

	first := advisoryRun(t, func() advisoryResult { return advisoryResult{err: a.ExecuteInitialize(ctx)} })
	advisoryEntered(t, entered)
	second := advisoryRun(t, func() advisoryResult { return advisoryResult{err: b.ExecuteInitialize(ctx)} })
	awaitLockAttempt(t, observer, key)
	time.Sleep(advisoryPollMax / 2)
	select {
	case r := <-second:
		t.Fatalf("the second migrator finished while the first held the lock: %v", r.err)
	default:
	}
	require.EqualValues(t, 1, advisoryRows(t, observer, key, true))

	start := time.Now()
	releaseOnce.Do(func() { close(release) })
	require.NoError(t, doneWithin(t, first, "the migrator building the index").err,
		"the concurrent index build must not wait forever for the peer waiting for the lock")
	require.NoError(t, doneWithin(t, second, "the waiting migrator").err)
	require.Less(t, time.Since(start), concurrentIndexBound)
	requireValidProbeIndex(t, observer, area)
	require.Zero(t, advisoryRows(t, observer, key, true))
	require.Zero(t, advisoryRows(t, observer, key, false))
}

// The reverse of a mixed pair: a migrator of an EARLIER release holds the lock the blocking way
// and builds an index concurrently on a second session, while this release's migrator waits.
func TestConcurrentIndexBuildByEarlierHolderWithThisReleaseWaiting(t *testing.T) {
	ctx := concurrentIndexContext(t)
	a, _, observer, key, area := advisoryStartup(t, func(tx *gorm.DB) error { return nil })
	createProbeTable(t, observer, area)

	holder, builder := pinnedConn(t), pinnedConn(t)
	_, err := holder.ExecContext(ctx, "SELECT pg_advisory_lock($1)", key)
	require.NoError(t, err)
	unlocked := false
	defer func() {
		if !unlocked {
			unlockCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, _ = holder.ExecContext(unlockCtx, "SELECT pg_advisory_unlock($1)", key)
		}
	}()

	waiter := advisoryRun(t, func() advisoryResult { return advisoryResult{err: a.ExecuteInitialize(ctx)} })
	awaitLockAttempt(t, observer, key)

	buildCtx, cancel := context.WithTimeout(ctx, concurrentIndexBound/2)
	defer cancel()
	_, err = builder.ExecContext(buildCtx, fmt.Sprintf(`CREATE INDEX CONCURRENTLY ix_probe ON %q.probe_rows (v)`, area))
	require.NoError(t, err, "the earlier holder's concurrent index build must not wait for this release's waiter")
	requireValidProbeIndex(t, observer, area)

	_, err = holder.ExecContext(ctx, "SELECT pg_advisory_unlock($1)", key)
	require.NoError(t, err)
	unlocked = true
	require.NoError(t, doneWithin(t, waiter, "the waiting migrator").err)
}

// The other mixed pair: this release holds the lock and builds an index concurrently while a
// migrator of an EARLIER release waits in a blocking pg_advisory_lock. The holder cancels that
// waiter, so the build finishes and the older pod restarts rather than both hanging.
func TestConcurrentIndexBuildCancelsWaiterOfEarlierRelease(t *testing.T) {
	ctx := concurrentIndexContext(t)
	entered, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })
	var area string
	a, _, observer, key, area := advisoryStartup(t, func(tx *gorm.DB) error {
		return concurrentIndexMigration(ctx, area, entered, release)(tx)
	})
	createProbeTable(t, observer, area)

	first := advisoryRun(t, func() advisoryResult { return advisoryResult{err: a.ExecuteInitialize(ctx)} })
	advisoryEntered(t, entered)
	old := pinnedConn(t)
	oldWaiter := advisoryRun(t, func() advisoryResult {
		_, err := old.ExecContext(ctx, "SELECT pg_advisory_lock($1)", key)
		return advisoryResult{err: err}
	})
	advisoryWait(t, observer, key, false, 1)

	releaseOnce.Do(func() { close(release) })
	require.NoError(t, doneWithin(t, first, "the migrator building the index").err,
		"the build must not wait forever for an earlier release's blocking waiter")
	requireValidProbeIndex(t, observer, area)
	oldErr := doneWithin(t, oldWaiter, "the earlier release's waiter").err
	var pgErr *pgconn.PgError
	require.True(t, errors.As(oldErr, &pgErr), "the earlier release's waiter must be cancelled, got %v", oldErr)
	require.Equal(t, "57014", pgErr.Code, "query_canceled")
	require.Zero(t, advisoryRows(t, observer, key, true))
}

// awaitSweeps waits until n more sweeps have completed than had when it was called: proof that
// a sweep ran AFTER whatever the caller set up, rather than a sleep that hopes one did.
func awaitSweeps(t *testing.T, n int64) {
	t.Helper()
	from := advisorySweeps.Load()
	require.Eventually(t, func() bool { return advisorySweeps.Load() >= from+n },
		5*advisorySweepInterval+5*time.Second, 10*time.Millisecond, "no sweep completed")
}

// awaitSnapshotWait waits until some backend in this database waits on a virtualxid lock: an
// index build waiting for an older snapshot.
func awaitSnapshotWait(t *testing.T, observer *gorm.DB) {
	t.Helper()
	require.Eventually(t, func() bool {
		var n int64
		err := observer.Raw(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database()
 AND wait_event_type = 'Lock' AND wait_event = 'virtualxid'`).Scan(&n).Error
		return err == nil && n > 0
	}, 10*time.Second, 10*time.Millisecond, "no index build waited for an older snapshot")
}

// blockingWaiter plays a pod of an earlier release: one session waiting in a blocking
// pg_advisory_lock. It returns the worker's result channel.
func blockingWaiter(t *testing.T, ctx context.Context, key int64) <-chan advisoryResult {
	t.Helper()
	conn := pinnedConn(t)
	return advisoryRun(t, func() advisoryResult {
		_, err := conn.ExecContext(ctx, "SELECT pg_advisory_lock($1)", key)
		if err == nil {
			_, err = conn.ExecContext(ctx, "SELECT pg_advisory_unlock($1)", key)
		}
		return advisoryResult{err: err}
	})
}

func requireQueryCanceled(t *testing.T, err error, what string) {
	t.Helper()
	var pgErr *pgconn.PgError
	require.True(t, errors.As(err, &pgErr), "%s must be cancelled, got %v", what, err)
	require.Equal(t, "57014", pgErr.Code, "%s: query_canceled", what)
}

func TestAdvisorySweepRefusesForeignWaiterAndCancelsSameRoleWaiter(t *testing.T) {
	ctx := concurrentIndexContext(t)
	observer := advisoryPool(t)
	area := fmt.Sprintf("advisory_%d", time.Now().UnixNano())
	require.NoError(t, observer.Exec(fmt.Sprintf(`CREATE ROLE %q LOGIN NOINHERIT PASSWORD 'postgres'`, area)).Error)
	t.Cleanup(func() { require.NoError(t, observer.Exec(fmt.Sprintf(`DROP ROLE %q`, area)).Error) })
	require.NoError(t, observer.Exec(fmt.Sprintf(`CREATE SCHEMA %q AUTHORIZATION %q`, area, area)).Error)
	t.Cleanup(func() { require.NoError(t, observer.Exec(fmt.Sprintf(`DROP SCHEMA %q CASCADE`, area)).Error) })
	createProbeTable(t, observer, area)

	// Use real logins because PostgreSQL checks the target backend's login role.
	host, port := itServer(t)
	dsn := postgresKeywordDSN(area, "postgres", host, int32(port), "postgres", "disable",
		map[string]string{"connect_timeout": "5", "statement_timeout": "15s"})
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	pinRole := func() *sql.Conn {
		conn, err := pool.Conn(ctx)
		require.NoError(t, err)
		t.Cleanup(func() { _ = conn.Close() })
		return conn
	}
	holder, sweeper := pinnedConn(t), pinRole()
	foreign, sameRole, shared := pinnedConn(t), pinRole(), pinRole()
	key := AdvisoryLockKey(area)
	_, err = holder.ExecContext(ctx, "SELECT pg_advisory_lock($1)", key)
	require.NoError(t, err)
	defer discardConn(holder)

	pid := func(conn *sql.Conn) int {
		var n int
		require.NoError(t, conn.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&n))
		return n
	}
	foreignPID, sameRolePID, sharedPID := pid(foreign), pid(sameRole), pid(shared)
	wait := func(conn *sql.Conn, stmt string) <-chan advisoryResult {
		return advisoryRun(t, func() advisoryResult {
			_, err := conn.ExecContext(ctx, stmt, key)
			return advisoryResult{err: err}
		})
	}
	foreignWait := wait(foreign, "SELECT pg_advisory_lock($1)")
	sameRoleWait := wait(sameRole, "SELECT pg_advisory_lock($1)")
	sharedWait := wait(shared, "SELECT pg_advisory_lock_shared($1)")
	advisoryWait(t, observer, key, false, 3)

	// This visible virtualxid wait and its blockers represent a sweep that sees
	// all three candidates at once. Supply the blocker list because a real build
	// waits on one virtualxid at a time. The advisory wait rows and signals are real.
	builder := pinRole()
	builderPID := pid(builder)
	_, err = builder.ExecContext(ctx, fmt.Sprintf(`CREATE TABLE %q.vxid_probe (v integer)`, area))
	require.NoError(t, err)
	build := advisoryRun(t, func() advisoryResult {
		_, err := builder.ExecContext(ctx, fmt.Sprintf(`CREATE INDEX CONCURRENTLY vxid_idx ON %q.vxid_probe (v)`, area))
		return advisoryResult{err: err}
	})
	require.Eventually(t, func() bool {
		var waiting bool
		err := observer.WithContext(ctx).Raw(`SELECT EXISTS (SELECT 1 FROM pg_stat_activity
 WHERE pid = ? AND wait_event_type = 'Lock' AND wait_event = 'virtualxid')`, builderPID).Scan(&waiting).Error
		return err == nil && waiting
	}, 5*time.Second, 10*time.Millisecond)
	_, err = sweeper.ExecContext(ctx, fmt.Sprintf(`CREATE FUNCTION %q.pg_blocking_pids(integer) RETURNS integer[]
 LANGUAGE sql AS $$ SELECT ARRAY[%d, %d, %d] $$`, area, foreignPID, sameRolePID, sharedPID))
	require.NoError(t, err)
	_, err = sweeper.ExecContext(ctx, fmt.Sprintf(`SET search_path = %q, pg_catalog`, area))
	require.NoError(t, err)
	_, err = sweeper.ExecContext(ctx, "SELECT pg_cancel_backend($1)", foreignPID)
	var denied *pgconn.PgError
	require.ErrorAs(t, err, &denied)
	require.Equal(t, "42501", denied.Code)

	logs := logSink.Capture(t)
	require.NoError(t, cancelBlockingAdvisoryWaiters(ctx, sweeper, key))
	requireQueryCanceled(t, doneWithin(t, sameRoleWait, "same-role v1.14 waiter").err, "same-role v1.14 waiter")
	messages := advisoryWaiterMessages(t, logs.String())
	require.Contains(t, messages[foreignPID], "Could not cancel a session")
	require.Contains(t, messages[sameRolePID], "Cancelled a session")
	require.NotContains(t, messages, sharedPID)
	require.EqualValues(t, 2, advisoryRows(t, observer, key, false), "foreign-role and shared waiters should still wait")

	for _, target := range []struct {
		pid  int
		done <-chan advisoryResult
	}{{foreignPID, foreignWait}, {sharedPID, sharedWait}} {
		var cancelled bool
		require.NoError(t, holder.QueryRowContext(ctx, "SELECT pg_cancel_backend($1)", target.pid).Scan(&cancelled))
		require.True(t, cancelled)
		requireQueryCanceled(t, doneWithin(t, target.done, "remaining waiter").err, "remaining waiter")
	}
	require.NoError(t, doneWithin(t, build, "concurrent index build").err)
}

// Shadow one lock function on just the caller's connection. The observer
// still sees the real locks, even after a statement error on the caller.
func advisoryFault(t *testing.T, ctx context.Context, function string) (*gorm.DB, *gorm.DB, int64) {
	t.Helper()
	db, observer := advisoryPool(t), advisoryPool(t)
	key := AdvisoryLockKey(fmt.Sprintf("%s/%d", t.Name(), time.Now().UnixNano()))
	area := fmt.Sprintf("advisory_%d", time.Now().UnixNano())
	require.NoError(t, observer.Exec(fmt.Sprintf(`CREATE SCHEMA %q`, area)).Error)
	t.Cleanup(func() { require.NoError(t, observer.Exec(fmt.Sprintf(`DROP SCHEMA %q CASCADE`, area)).Error) })
	require.NoError(t, observer.Exec(fmt.Sprintf(`CREATE FUNCTION %q.%s`, area, function)).Error)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	_, err = pool.ExecContext(ctx, fmt.Sprintf(`SET search_path = %q, pg_catalog`, area))
	require.NoError(t, err)
	return db, observer, key
}

func TestTryAdvisoryLockDiscardsUncertainSessionPostgres(t *testing.T) {
	for _, tc := range []struct {
		name, function string
		acquireFailed  bool
		workErr        error
	}{
		{"acquire error after grant", `pg_try_advisory_lock(bigint) RETURNS boolean
 LANGUAGE plpgsql AS $$ BEGIN
   PERFORM pg_catalog.pg_try_advisory_lock($1);
   RAISE EXCEPTION 'lost grant reply';
 END; $$`, true, nil},
		{"unlock error", `pg_advisory_unlock(bigint) RETURNS boolean
 LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'unlock refused'; END; $$`, false, errors.New("pass failed")},
		{"unlock false", `pg_advisory_unlock(bigint) RETURNS boolean
 LANGUAGE sql AS $$ SELECT false $$`, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := advisoryContext(t)
			db, observer, key := advisoryFault(t, ctx, tc.function)
			pool, err := db.DB()
			require.NoError(t, err)
			called := false
			ran, err := (&RdbManager{Database: db}).TryAdvisoryLock(ctx, key, func() error {
				called = true
				require.EqualValues(t, 1, advisoryRows(t, observer, key, true))
				return tc.workErr
			})
			require.Equal(t, !tc.acquireFailed, called)
			require.Equal(t, called, ran)
			if tc.acquireFailed {
				require.ErrorContains(t, err, "lost grant reply")
			} else {
				require.Equal(t, tc.workErr, err, "cleanup changed the pass result")
			}
			// Closing a connection need not wait for PostgreSQL to finish teardown.
			advisoryWait(t, observer, key, true, 0)
			require.Zero(t, pool.Stats().OpenConnections, "uncertain session returned to pool")
			ran, err = (&RdbManager{Database: observer}).TryAdvisoryLock(ctx, key, func() error { return nil })
			require.NoError(t, err)
			require.True(t, ran)
		})
	}
}

func TestAdvisoryAcquireTimeoutEndsPostgresSession(t *testing.T) {
	ctx := concurrentIndexContext(t)
	db, observer, key := advisoryFault(t, ctx, `pg_try_advisory_lock(bigint) RETURNS boolean
 LANGUAGE plpgsql AS $$ BEGIN
   PERFORM pg_catalog.pg_try_advisory_lock($1);
   PERFORM pg_sleep(15);
   RETURN true;
 END; $$`)

	started := time.Now()
	waiter := advisoryRun(t, func() advisoryResult {
		result := advisoryResult{}
		result.err = (&RdbManager{Database: db}).WithAdvisoryLock(ctx, key, func(context.Context) error {
			result.ran = true
			return nil
		})
		return result
	})
	advisoryWait(t, observer, key, true, 1)
	result := doneWithin(t, waiter, "timed-out acquire")
	require.ErrorIs(t, result.err, context.DeadlineExceeded)
	require.False(t, result.ran)
	require.Less(t, time.Since(started), advisorySweepTimeout+2*time.Second)
	advisoryWait(t, observer, key, true, 0)
}

// A blocking waiter that holds up no snapshot wait is left alone, and so is one waiting for a
// different lock that does hold up a build: the sweep cancels a session only when both are true
// of it. Each decoy key shares one half of this key, so dropping either half of the key test from
// the sweep cancels a decoy.
func TestAdvisoryHolderLeavesHarmlessBlockingWaitersAlone(t *testing.T) {
	for _, decoy := range []struct {
		name string
		flip int64
	}{{"same low half", 1 << 40}, {"same high half", 1}} {
		t.Run(decoy.name, func(t *testing.T) {
			ctx := concurrentIndexContext(t)
			observer := advisoryPool(t)
			a := &RdbManager{Database: advisoryPool(t)}
			area := fmt.Sprintf("advisory_%d", time.Now().UnixNano())
			require.NoError(t, observer.Exec(fmt.Sprintf(`CREATE SCHEMA %q`, area)).Error)
			t.Cleanup(func() { require.NoError(t, observer.Exec(fmt.Sprintf(`DROP SCHEMA %q CASCADE`, area)).Error) })
			createProbeTable(t, observer, area)
			key := AdvisoryLockKey(t.Name() + "/" + area)
			otherKey := key ^ decoy.flip

			// The decoy lock, held elsewhere, with a blocking waiter the build will wait for.
			otherHolder := pinnedConn(t)
			_, err := otherHolder.ExecContext(ctx, "SELECT pg_advisory_lock($1)", otherKey)
			require.NoError(t, err)
			otherWaiter := blockingWaiter(t, ctx, otherKey)
			advisoryWait(t, observer, otherKey, false, 1)

			entered, release := make(chan struct{}), make(chan struct{})
			var releaseOnce sync.Once
			defer releaseOnce.Do(func() { close(release) })
			builder := pinnedConn(t)
			held := advisoryRun(t, func() advisoryResult {
				return advisoryResult{err: a.WithAdvisoryLock(ctx, key, func(ctx context.Context) error {
					close(entered)
					select {
					case <-release:
					case <-ctx.Done():
						return ctx.Err()
					}
					_, err := builder.ExecContext(ctx, fmt.Sprintf(`CREATE INDEX CONCURRENTLY ix_probe ON %q.probe_rows (v)`, area))
					return err
				})}
			})
			advisoryEntered(t, entered)

			// A blocking waiter for THIS lock while nothing builds holds up no one: sweeps that
			// ran while it waited leave it waiting. The test then ends its wait itself.
			ownCtx, ownCancel := context.WithCancel(ctx)
			defer ownCancel()
			ownWaiter := blockingWaiter(t, ownCtx, key)
			advisoryWait(t, observer, key, false, 1)
			awaitSweeps(t, 2)
			require.EqualValues(t, 1, advisoryRows(t, observer, key, false), "a waiter holding up nothing was cancelled")
			ownCancel()
			require.ErrorIs(t, doneWithin(t, ownWaiter, "this lock's blocking waiter").err, context.Canceled)
			advisoryWait(t, observer, key, false, 0)

			// Now build. The build waits for the decoy's blocking waiter, which is not this
			// holder's to cancel: after sweeps that ran during that wait, it still waits.
			releaseOnce.Do(func() { close(release) })
			awaitSnapshotWait(t, observer)
			awaitSweeps(t, 2)
			require.EqualValues(t, 1, advisoryRows(t, observer, otherKey, false), "a waiter for another lock was cancelled")
			select {
			case r := <-held:
				t.Fatalf("the build finished while a waiter it must wait for still waited: %v", r.err)
			default:
			}

			// The decoy's holder lets go: its waiter's statement ends and the build completes.
			_, err = otherHolder.ExecContext(ctx, "SELECT pg_advisory_unlock($1)", otherKey)
			require.NoError(t, err)
			require.NoError(t, doneWithin(t, otherWaiter, "the decoy lock's waiter").err)
			require.NoError(t, doneWithin(t, held, "the holder's build").err)
			requireValidProbeIndex(t, observer, area)
		})
	}
}

// Two pods of an EARLIER release deadlocked during a rollout: one holds the migration lock and
// builds an index, the other waits for that lock the blocking way and holds the build up. Neither
// ever sweeps. A migrator of this release starting beside them can only wait, and its wait must
// break the cycle: it cancels the old waiter, the build finishes, and it then gets the lock.
func TestWaiterBreaksCycleBetweenTwoEarlierReleasePods(t *testing.T) {
	ctx := concurrentIndexContext(t)
	a, _, observer, key, area := advisoryStartup(t, func(tx *gorm.DB) error { return nil })
	createProbeTable(t, observer, area)

	holder, builderConn := pinnedConn(t), pinnedConn(t)
	_, err := holder.ExecContext(ctx, "SELECT pg_advisory_lock($1)", key)
	require.NoError(t, err)
	unlocked := false
	defer func() {
		if !unlocked {
			unlockCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, _ = holder.ExecContext(unlockCtx, "SELECT pg_advisory_unlock($1)", key)
		}
	}()
	oldWaiter := blockingWaiter(t, ctx, key)
	advisoryWait(t, observer, key, false, 1)
	build := advisoryRun(t, func() advisoryResult {
		_, err := builderConn.ExecContext(ctx, fmt.Sprintf(`CREATE INDEX CONCURRENTLY ix_probe ON %q.probe_rows (v)`, area))
		return advisoryResult{err: err}
	})
	awaitSnapshotWait(t, observer)

	// The two old pods are stuck. A migrator of this release arrives and waits for the lock.
	newcomer := advisoryRun(t, func() advisoryResult { return advisoryResult{err: a.ExecuteInitialize(ctx)} })

	requireQueryCanceled(t, doneWithin(t, oldWaiter, "the earlier release's waiter").err, "the earlier release's waiter")
	require.NoError(t, doneWithin(t, build, "the earlier holder's index build").err,
		"the waiter of this release must break the cycle between the two older pods")
	requireValidProbeIndex(t, observer, area)
	_, err = holder.ExecContext(ctx, "SELECT pg_advisory_unlock($1)", key)
	require.NoError(t, err)
	unlocked = true
	require.NoError(t, doneWithin(t, newcomer, "the migrator of this release").err)
}

// The lock's session ends while fn still runs (here a terminated backend; in production a
// failover or a dropped connection). Postgres releases the lock, so a peer could take it; the
// guard must cancel fn's context with ErrAdvisoryLockLost, and the call must fail with it.
func TestWithAdvisoryLockCancelsWorkWhenTheLockSessionEnds(t *testing.T) {
	ctx := concurrentIndexContext(t)
	a := &RdbManager{Database: advisoryPool(t)}
	observer := advisoryPool(t)
	key := AdvisoryLockKey(fmt.Sprintf("%s/%d", t.Name(), time.Now().UnixNano()))
	entered := make(chan struct{})
	cause := make(chan error, 1)
	held := advisoryRun(t, func() advisoryResult {
		return advisoryResult{err: a.WithAdvisoryLock(ctx, key, func(ctx context.Context) error {
			close(entered)
			<-ctx.Done()
			cause <- context.Cause(ctx)
			return ctx.Err()
		})}
	})
	advisoryEntered(t, entered)
	var terminated bool
	require.NoError(t, observer.Raw(`SELECT pg_terminate_backend(pid) FROM pg_locks
 WHERE locktype = 'advisory' AND granted AND objsubid = 1
 AND classid::bigint = ((?::bigint >> 32) & 4294967295) AND objid::bigint = (?::bigint & 4294967295)`,
		key, key).Scan(&terminated).Error)
	require.True(t, terminated, "premise: the lock's session was terminated")

	err := doneWithin(t, held, "the guarded work").err
	require.ErrorIs(t, err, ErrAdvisoryLockLost, "the call must fail when its lock was lost")
	select {
	case c := <-cause:
		require.ErrorIs(t, c, ErrAdvisoryLockLost, "fn's context must be cancelled because the lock was lost")
	default:
		t.Fatal("fn's context was never cancelled")
	}
	// A peer can take the lock now, and fn is no longer running beside it.
	ran, err := (&RdbManager{Database: advisoryPool(t)}).TryAdvisoryLock(ctx, key, func() error { return nil })
	require.NoError(t, err)
	require.True(t, ran)
}

// An unlock the server does not confirm must not hand a session that may still hold the lock
// back to the pool: the connection is discarded, which ends the session and its lock.
func TestWithAdvisoryLockDiscardsAConnectionWhoseUnlockFailed(t *testing.T) {
	ctx := concurrentIndexContext(t)
	db := advisoryPool(t)
	a := &RdbManager{Database: db}
	observer := advisoryPool(t)
	key := AdvisoryLockKey(fmt.Sprintf("%s/%d", t.Name(), time.Now().UnixNano()))
	saved := releaseAdvisoryLock
	t.Cleanup(func() { releaseAdvisoryLock = saved })
	releaseAdvisoryLock = func(*sql.Conn, int64) (bool, error) { return false, errors.New("planted: unlock refused") }

	// Unconfirmed, the release cannot show fn ran under the lock, so the call fails too.
	require.ErrorIs(t, a.WithAdvisoryLock(ctx, key, func(context.Context) error { return nil }), ErrAdvisoryLockLost)
	// The pool keeps idle connections, so a kept connection would still hold the lock here.
	require.Eventually(t, func() bool { return advisoryRows(t, observer, key, true) == 0 },
		5*time.Second, 10*time.Millisecond, "the session whose unlock failed went back to the pool holding the lock")
}

// The migration chain runs on the lock-guarded context: when the lock's session ends mid-chain,
// the statement in flight is cancelled at once, not left to run beside a peer that took the lock.
func TestMigrationChainStopsWhenItsLockIsLost(t *testing.T) {
	ctx := concurrentIndexContext(t)
	entered := make(chan struct{})
	var once sync.Once
	a, _, observer, key, _ := advisoryStartup(t, func(tx *gorm.DB) error {
		once.Do(func() { close(entered) })
		return tx.Exec("SELECT pg_sleep(60)").Error
	})
	first := advisoryRun(t, func() advisoryResult { return advisoryResult{err: a.ExecuteInitialize(ctx)} })
	advisoryEntered(t, entered)
	sleeping := func() int64 {
		var n int64
		require.NoError(t, observer.Raw(`SELECT count(*) FROM pg_stat_activity
 WHERE datname = current_database() AND state = 'active' AND query = 'SELECT pg_sleep(60)'`).Scan(&n).Error)
		return n
	}
	require.Eventually(t, func() bool { return sleeping() == 1 }, 5*time.Second, 10*time.Millisecond,
		"premise: the chain's statement is running on the server")
	var terminated bool
	require.NoError(t, observer.Raw(`SELECT pg_terminate_backend(pid) FROM pg_locks
 WHERE locktype = 'advisory' AND granted AND objsubid = 1
 AND classid::bigint = ((?::bigint >> 32) & 4294967295) AND objid::bigint = (?::bigint & 4294967295)`,
		key, key).Scan(&terminated).Error)
	require.True(t, terminated, "premise: the lock's session was terminated")
	start := time.Now()
	err := doneWithin(t, first, "the migrator that lost its lock").err
	require.ErrorIs(t, err, ErrAdvisoryLockLost)
	require.Less(t, time.Since(start), 3*advisorySweepInterval+2*time.Second,
		"the chain's statement must be cancelled when the lock is lost, not run to its end")
	// Returning is not enough: the server must have stopped running it too.
	require.Eventually(t, func() bool { return sleeping() == 0 }, 5*time.Second, 10*time.Millisecond,
		"the chain's statement still runs on the server after the call returned")
}

// The lock's session ends and fn returns before the guard's next check: the loss is then found
// only at release, and the call must still fail rather than report work done without the lock
// as done.
func TestWithAdvisoryLockFailsWhenTheLockWasLostBeforeTheNextCheck(t *testing.T) {
	ctx := concurrentIndexContext(t)
	a := &RdbManager{Database: advisoryPool(t)}
	observer := advisoryPool(t)
	key := AdvisoryLockKey(fmt.Sprintf("%s/%d", t.Name(), time.Now().UnixNano()))
	err := a.WithAdvisoryLock(ctx, key, func(context.Context) error {
		var terminated bool
		if err := observer.Raw(`SELECT pg_terminate_backend(pid) FROM pg_locks
 WHERE locktype = 'advisory' AND granted AND objsubid = 1
 AND classid::bigint = ((?::bigint >> 32) & 4294967295) AND objid::bigint = (?::bigint & 4294967295)`,
			key, key).Scan(&terminated).Error; err != nil {
			return err
		}
		if !terminated {
			return errors.New("premise: the lock's session was not terminated")
		}
		// Let the backend finish exiting, well inside one guard interval.
		require.Eventually(t, func() bool { return advisoryRows(t, observer, key, true) == 0 },
			advisorySweepInterval/2, 5*time.Millisecond)
		return nil
	})
	require.ErrorIs(t, err, ErrAdvisoryLockLost, "work that finished after the lock was lost must not succeed")
}
