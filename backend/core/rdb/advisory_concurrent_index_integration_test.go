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

// A blocking waiter that holds up no snapshot wait is left alone, and so is one waiting for a
// different lock: the holder cancels a session only when both are true of it.
func TestAdvisoryHolderLeavesHarmlessBlockingWaitersAlone(t *testing.T) {
	ctx := concurrentIndexContext(t)
	observer := advisoryPool(t)
	a := &RdbManager{Database: advisoryPool(t)}
	area := fmt.Sprintf("advisory_%d", time.Now().UnixNano())
	require.NoError(t, observer.Exec(fmt.Sprintf(`CREATE SCHEMA %q`, area)).Error)
	t.Cleanup(func() { require.NoError(t, observer.Exec(fmt.Sprintf(`DROP SCHEMA %q CASCADE`, area)).Error) })
	createProbeTable(t, observer, area)
	key := AdvisoryLockKey(t.Name() + "/" + area)
	// The same low half, so a sweep that compared objid alone would take it for this key.
	otherKey := key ^ (1 << 40)

	// Another lock, held elsewhere, with a blocking waiter whose snapshot the build will wait for.
	otherHolder := pinnedConn(t)
	_, err := otherHolder.ExecContext(ctx, "SELECT pg_advisory_lock($1)", otherKey)
	require.NoError(t, err)
	otherWaiterConn := pinnedConn(t)
	otherWaiter := advisoryRun(t, func() advisoryResult {
		_, err := otherWaiterConn.ExecContext(ctx, "SELECT pg_advisory_lock($1)", otherKey)
		return advisoryResult{err: err}
	})
	advisoryWait(t, observer, otherKey, false, 1)

	entered, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })
	builder := pinnedConn(t)
	held := advisoryRun(t, func() advisoryResult {
		return advisoryResult{err: a.WithAdvisoryLock(ctx, key, func() error {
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
	// A blocking waiter for THIS lock while the holder builds nothing: it holds up no one, so
	// several sweeps must leave it waiting. The test then ends its wait itself.
	ownCtx, ownCancel := context.WithCancel(ctx)
	defer ownCancel()
	ownWaiterConn := pinnedConn(t)
	ownWaiter := advisoryRun(t, func() advisoryResult {
		_, err := ownWaiterConn.ExecContext(ownCtx, "SELECT pg_advisory_lock($1)", key)
		return advisoryResult{err: err}
	})
	advisoryWait(t, observer, key, false, 1)
	time.Sleep(3 * advisorySweepInterval)
	require.EqualValues(t, 1, advisoryRows(t, observer, key, false), "a waiter holding up nothing was cancelled")
	ownCancel()
	require.ErrorIs(t, doneWithin(t, ownWaiter, "this lock's blocking waiter").err, context.Canceled)
	advisoryWait(t, observer, key, false, 0)

	// Now build. The build waits for the other lock's blocking waiter, which is not this
	// holder's to cancel: it must still be waiting, and the build with it, after several sweeps.
	releaseOnce.Do(func() { close(release) })
	time.Sleep(3 * advisorySweepInterval)
	require.EqualValues(t, 1, advisoryRows(t, observer, otherKey, false), "a waiter for another lock was cancelled")
	select {
	case r := <-held:
		t.Fatalf("the build finished while a waiter it must wait for still waited: %v", r.err)
	default:
	}

	// The other lock's holder lets go: its waiter's statement ends and the build completes.
	_, err = otherHolder.ExecContext(ctx, "SELECT pg_advisory_unlock($1)", otherKey)
	require.NoError(t, err)
	require.NoError(t, doneWithin(t, otherWaiter, "the other lock's waiter").err)
	require.NoError(t, doneWithin(t, held, "the holder's build").err)
	requireValidProbeIndex(t, observer, area)
	_, err = otherWaiterConn.ExecContext(ctx, "SELECT pg_advisory_unlock($1)", otherKey)
	require.NoError(t, err)
}
