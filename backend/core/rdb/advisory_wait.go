// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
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

// advisorySweepInterval is how often a holder checks that it still holds its lock and looks for a
// blocking waiter to cancel, and the least time between two sweeps by a waiter. Each is one short
// catalog query.
const advisorySweepInterval = time.Second

// advisorySweepTimeout bounds one sweep or ownership check. A statement on the lock's connection
// that outlives it may make the driver close that connection, which ends the lock, so running out
// is treated exactly as losing the lock: the guarded work is cancelled and the call fails. A lost
// lock is therefore noticed within advisorySweepInterval plus this bound.
const advisorySweepTimeout = 5 * time.Second

// ErrAdvisoryLockLost is matched (errors.Is) by the error WithAdvisoryLock returns when the
// session holding its lock ended, or could no longer be shown to hold it, while fn ran. The
// context handed to fn is cancelled with it as the cause, so the guarded work stops.
var ErrAdvisoryLockLost = errors.New("advisory lock lost while its work ran")

// advisorySweeps counts completed sweeps, by holders and waiters both. Tests read it to know a
// sweep ran after a condition they set up, rather than sleeping and hoping one did.
var advisorySweeps atomic.Int64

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
// While it waits it also sweeps (cancelBlockingAdvisoryWaiters), at most once per
// advisorySweepInterval. That is for pods of an EARLIER release, which wait the blocking way: two
// of them can hold each other up exactly as above, one holding the lock and building, the other
// blocked on it, and neither ever sweeps. A rolling upgrade then starts a pod of this release that
// can only wait behind them. The sweep's test names its own target precisely enough that who runs
// it does not matter, so the waiter breaks that cycle and the upgrade proceeds.
//
// Polling gives up FIFO order among waiters. Every caller is a startup step or a reconcile that
// only has to run once at a time, so the order in which waiters get the lock is not part of
// what it promises.
func acquireAdvisoryLock(ctx context.Context, conn *sql.Conn, key int64) error {
	delay := advisoryPollMin
	var lastSweep time.Time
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
		if time.Since(lastSweep) >= advisorySweepInterval {
			lastSweep = time.Now()
			if err := cancelBlockingAdvisoryWaiters(ctx, conn, key); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				// The waiter holds nothing yet, so a failed sweep costs nothing: the next poll
				// either works or reports the connection's failure itself.
				log.Warn().Err(err).Int64("key", key).Msg("Could not look for sessions blocking on this advisory lock.")
			}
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
// would only restart an older pod for nothing. Any blocking waiter on the key qualifies, not only
// an earlier release's pg_advisory_lock: a transaction waiting in pg_advisory_xact_lock on the
// same key that holds up a build is in the same cycle (it waits for the key's holder, and the
// build cannot finish until it does), and leaving it would leave that cycle hanging.
//
// One race is left, and it is harmless. The rows are read and the signal sent in one statement,
// but not atomically: a waiter granted the lock in between receives the cancel in its next
// statement. That session was waiting for a migration lock that a build was stuck behind: an
// earlier release's migrator, which fails its start and retries. And this release's own waiters never match,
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

// holdsAdvisoryLockStmt reports whether THIS session holds the advisory lock $1.
const holdsAdvisoryLockStmt = `SELECT EXISTS (SELECT 1 FROM pg_locks
 WHERE pid = pg_backend_pid() AND locktype = 'advisory' AND granted AND objsubid = 1
 AND classid::bigint = (($1::bigint >> 32) & 4294967295)
 AND objid::bigint = ($1::bigint & 4294967295))`

// guardAdvisoryLock runs, until the returned stop is called, a watch on conn (the connection
// holding the lock key) that does two things every advisorySweepInterval.
//
// It checks that the session still holds the lock. If the session ended (a terminated backend, a
// failover, a dropped connection) or cannot be shown to hold it within advisorySweepTimeout,
// Postgres may already have handed the lock to a peer, so the watch cancels the guarded context
// with ErrAdvisoryLockLost and stops. fn's statements run on OTHER pooled connections, which
// outlive the lock's session; cancelling them is what keeps fn from carrying on beside the peer.
// The overlap is bounded by the interval plus one check, not removed: fn's work is not on the
// lock's connection, so nothing can make the two end at the same instant.
//
// And it cancels a blocking waiter caught holding up a snapshot wait (cancelBlockingAdvisoryWaiters),
// the mixed-release half of the deadlock acquireAdvisoryLock avoids. A refused cancel is logged
// and the watch carries on.
//
// stop waits for an in-flight check, which advisorySweepTimeout bounds, so the connection is free
// again when it returns; lost reports whether the watch saw the lock lost.
func guardAdvisoryLock(ctx context.Context, conn *sql.Conn, key int64, cancel context.CancelCauseFunc) (stop func() (lost bool)) {
	done := make(chan struct{})
	finished := make(chan struct{})
	var lostLock atomic.Bool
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
			if err := checkAdvisoryLockHeld(ctx, conn, key); err != nil {
				if ctx.Err() != nil {
					return // fn is being cancelled by its caller; that is not a lost lock
				}
				log.Error().Err(err).Int64("key", key).
					Msg("This session no longer holds its advisory lock; cancelling the work it guarded.")
				lostLock.Store(true)
				cancel(fmt.Errorf("%w: %v", ErrAdvisoryLockLost, err))
				return
			}
			select {
			case <-done:
				return // stop was asked for during the check: start nothing more on the connection
			default:
			}
			if err := cancelBlockingAdvisoryWaiters(ctx, conn, key); err != nil && ctx.Err() == nil {
				log.Warn().Err(err).Int64("key", key).Msg("Could not look for sessions blocking on this advisory lock.")
				// A failed sweep (a timeout above all, on which the driver may close the
				// connection) can have cost the lock: check ownership now, not a tick later.
				if lerr := checkAdvisoryLockHeld(ctx, conn, key); lerr != nil && ctx.Err() == nil {
					log.Error().Err(lerr).Int64("key", key).
						Msg("This session no longer holds its advisory lock; cancelling the work it guarded.")
					lostLock.Store(true)
					cancel(fmt.Errorf("%w: %v", ErrAdvisoryLockLost, lerr))
					return
				}
			}
		}
	}()
	var once sync.Once
	return func() bool {
		once.Do(func() {
			close(done)
			<-finished
		})
		return lostLock.Load()
	}
}

func checkAdvisoryLockHeld(ctx context.Context, conn *sql.Conn, key int64) error {
	qctx, cancel := context.WithTimeout(ctx, advisorySweepTimeout)
	defer cancel()
	var held bool
	if err := conn.QueryRowContext(qctx, holdsAdvisoryLockStmt, key).Scan(&held); err != nil {
		return err
	}
	if !held {
		return errors.New("the session is alive but no longer holds the lock")
	}
	return nil
}

// cancelBlockingAdvisoryWaiters runs cancelBlockingWaitersStmt once on conn, bounded by
// advisorySweepTimeout, and logs what it signalled.
func cancelBlockingAdvisoryWaiters(ctx context.Context, conn *sql.Conn, key int64) error {
	qctx, cancel := context.WithTimeout(ctx, advisorySweepTimeout)
	defer cancel()
	rows, err := conn.QueryContext(qctx, cancelBlockingWaitersStmt, key)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var pid int64
		var cancelled bool
		if err := rows.Scan(&pid, &cancelled); err != nil {
			return err
		}
		if cancelled {
			log.Warn().Int64("key", key).Int64("pid", pid).
				Msg("Cancelled a session waiting for this advisory lock the blocking way while a concurrent " +
					"index build waited for it (a pod of an earlier release, which restarts).")
		} else {
			log.Warn().Int64("key", key).Int64("pid", pid).
				Msg("Could not cancel a session waiting for this advisory lock the blocking way while a " +
					"concurrent index build waits for it; the build stays blocked until that session ends.")
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	advisorySweeps.Add(1)
	return nil
}

// releaseAdvisoryLock releases key on conn and reports whether the server confirmed it. A
// variable so a test can plant an unlock that fails.
var releaseAdvisoryLock = func(conn *sql.Conn, key int64) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var released bool
	err := conn.QueryRowContext(ctx, "SELECT pg_advisory_unlock($1)", key).Scan(&released)
	return released, err
}

// discardConn makes conn's physical connection unusable to the pool: database/sql closes a
// connection whose Raw callback reports driver.ErrBadConn, which ends its session and every
// session-level lock with it. conn is closed afterwards; later calls on it fail.
func discardConn(conn *sql.Conn) {
	_ = conn.Raw(func(any) error { return driver.ErrBadConn })
}
