// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"context"
	"database/sql"
	"sync"
	"time"

	"github.com/rs/zerolog/log"
)

// The poll interval of a waiting acquire starts small, so a lock released a moment later is
// taken a moment later, and doubles to a ceiling, so a pod waiting out a long migration asks
// about once a second.
const (
	advisoryPollMin = 25 * time.Millisecond
	advisoryPollMax = time.Second
)

// advisorySweepInterval is how often a holder looks for a blocking waiter to cancel. A snapshot
// wait it breaks has been stuck at most this long; every sweep is one short catalog query.
const advisorySweepInterval = time.Second

// acquireAdvisoryLock takes the session-level advisory lock key on conn, waiting until it is
// free or ctx ends.
//
// 🔴 IT POLLS ON PURPOSE. A blocking pg_advisory_lock is a running statement for as long as it
// waits, and a running statement holds a snapshot. CREATE INDEX CONCURRENTLY (and DROP and
// REINDEX ... CONCURRENTLY) waits for EVERY transaction in the database whose snapshot is older
// than its own, so a migration that builds an index concurrently while a peer waits here would
// wait for the peer, which waits for the lock the migration's own pod holds. Postgres cannot see
// that cycle: the lock is held by one connection of the pod and the index is built on another.
// Between polls this connection is idle, with no transaction and no snapshot, so nothing waits
// on it for longer than one pg_try_advisory_lock.
//
// Polling gives up FIFO order among waiters. Every caller is a startup step or a reconcile that
// only has to run once at a time, so the order in which waiters get the lock is not part of
// what it promises.
func acquireAdvisoryLock(ctx context.Context, conn *sql.Conn, key int64) error {
	delay := advisoryPollMin
	for waited := false; ; waited = true {
		var acquired bool
		if err := conn.QueryRowContext(ctx, "SELECT pg_try_advisory_lock($1)", key).Scan(&acquired); err != nil {
			return err
		}
		if acquired {
			if waited {
				log.Info().Int64("key", key).Msg("Advisory lock acquired after a peer released it.")
			}
			return nil
		}
		if !waited {
			log.Info().Int64("key", key).Msg("Advisory lock is held by a peer; waiting for it to be released.")
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
		delay = min(2*delay, advisoryPollMax)
	}
}

// cancelBlockingWaitersStmt cancels every session that is waiting, the blocking way, for the
// advisory lock $1 in this database AND is holding up a snapshot wait (a backend waiting on a
// virtualxid lock, which is how CREATE INDEX CONCURRENTLY and its kin wait for older
// snapshots). A bigint advisory key appears in pg_locks as two unsigned 32-bit halves with
// objsubid 1.
//
// Both conditions are required. A waiter that holds up no one is left to wait: cancelling it
// would only restart an older pod for nothing. And this release's own waiters never match,
// because they never wait in pg_advisory_lock at all — only a pod from an earlier release, which
// still takes the lock the blocking way, can.
//
// The snapshot wait it holds up may be ANY backend's in the database, not only this holder's
// own build. That is deliberate. A cycle can run through two services: one service's build
// waits for an old waiter of a second service's lock, whose holder builds and waits for an old
// waiter of the first. Neither holder's own build is held up by its own waiter there, so a
// sweep that cancelled only those would leave that cycle hanging. The price of the wider test
// is that an old pod blocking someone else's build is restarted even when no cycle exists; it
// is in its startup anyway, and it starts normally once the builds are done.
const cancelBlockingWaitersStmt = `SELECT w.pid, pg_cancel_backend(w.pid)
 FROM pg_locks w
 WHERE w.locktype = 'advisory' AND NOT w.granted AND w.objsubid = 1
 AND w.database = (SELECT oid FROM pg_database WHERE datname = current_database())
 AND w.classid::bigint = (($1::bigint >> 32) & 4294967295)
 AND w.objid::bigint = ($1::bigint & 4294967295)
 AND EXISTS (SELECT 1 FROM pg_stat_activity a
   WHERE a.wait_event_type = 'Lock' AND a.wait_event = 'virtualxid'
   AND w.pid = ANY (pg_blocking_pids(a.pid)))`

// sweepBlockingAdvisoryWaiters runs, until the returned stop is called, a sweep on conn (the
// connection holding the lock key) that cancels a blocking waiter caught holding up a snapshot
// wait: the mixed-release half of the deadlock acquireAdvisoryLock avoids. An earlier release
// waits for the lock with a blocking pg_advisory_lock; if this holder builds an index
// concurrently meanwhile, the build waits for that waiter, which waits for this holder. The
// cancelled waiter's start fails and its pod restarts, polling or blocking again; by then the
// build has moved past its wait or the sweep catches it again.
//
// The sweep never fails the work it runs beside: a refused cancel (another role's session, no
// pg_signal_backend) is logged and the sweep carries on. stop waits for an in-flight sweep, so
// the connection is free again when it returns.
func sweepBlockingAdvisoryWaiters(conn *sql.Conn, key int64) (stop func()) {
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		ticker := time.NewTicker(advisorySweepInterval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
			}
			cancelBlockingAdvisoryWaiters(conn, key)
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			close(done)
			<-finished
		})
	}
}

func cancelBlockingAdvisoryWaiters(conn *sql.Conn, key int64) {
	// No deadline, on purpose. A client-side timeout on a statement in flight can make the
	// driver close the connection, and this is the connection holding the lock: the lock would
	// end while fn still runs, and a peer could enter beside it. The statement reads two
	// catalog views and signals backends; it waits on no lock, so it does not hang unless the
	// connection itself does, and then the lock is lost regardless.
	rows, err := conn.QueryContext(context.Background(), cancelBlockingWaitersStmt, key)
	if err != nil {
		log.Warn().Err(err).Int64("key", key).Msg("Could not look for sessions blocking on this advisory lock.")
		return
	}
	defer rows.Close()
	for rows.Next() {
		var pid int64
		var cancelled bool
		if err := rows.Scan(&pid, &cancelled); err != nil {
			log.Warn().Err(err).Int64("key", key).Msg("Could not read a session blocking on this advisory lock.")
			return
		}
		log.Warn().Int64("key", key).Int64("pid", pid).Bool("cancelled", cancelled).
			Msg("Cancelled a session waiting for this advisory lock the blocking way while a concurrent " +
				"index build waited for it (a pod of an earlier release, which restarts).")
	}
	if err := rows.Err(); err != nil {
		log.Warn().Err(err).Int64("key", key).Msg("Could not cancel a session blocking on this advisory lock.")
	}
}
