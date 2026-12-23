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

// advisorySweepTimeout bounds an acquire attempt, a waiter's sweep, or a holder's
// ownership checks and sweep together. A holder that runs out of time can no longer
// confirm ownership, so it cancels the guarded work and fails the call.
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
		qctx, cancel := context.WithTimeout(ctx, advisorySweepTimeout)
		err := conn.QueryRowContext(qctx, "SELECT pg_try_advisory_lock($1)", key).Scan(&acquired)
		if qerr := qctx.Err(); qerr != nil {
			err = qerr
		}
		cancel()
		if err != nil {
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
// Both conditions are required. A waiter that holds up no one is left to wait.
// Any exclusive blocking waiter on the key qualifies, including
// an earlier release's pg_advisory_lock: a transaction waiting in pg_advisory_xact_lock on the
// same key that holds up a build is in the same cycle (it waits for the key's holder, and the
// build cannot finish until it does), and leaving it would leave that cycle hanging.
//
// Reading the rows and sending the signal in the same statement leaves a race if the
// waiter acquires the lock before the signal arrives. A cancelled v1.14 startup migrator
// fails startup and retries. A v1.14 membership-enrollment reconcile runs in the
// background, so its pod keeps serving and the new pod can reconcile. If the signal
// races with the old background waiter's acquire, its session can retain the lock
// until it closes or the rollout removes that pod. New pods poll between attempts.
//
// The snapshot wait it holds up may be ANY backend's in the database, not only this holder's
// own build. That is deliberate. A cycle can run through two services: one service's build
// waits for an old waiter of a second service's lock, whose holder builds and waits for an old
// waiter of the first. Neither holder's own build is held up by its own waiter there, so a
// sweep that cancelled only those would leave that cycle hanging. An old waiter can
// therefore be cancelled when it blocks someone else's build even without a cycle.
//
// pg_cancel_backend raises 42501 on permission refusal. Match PostgreSQL's checks
// here so a refused row can be logged and other rows can still be signalled.
const cancelBlockingWaitersStmt = `SELECT w.pid,
 CASE WHEN (SELECT rolsuper FROM pg_roles WHERE rolname = current_user)
   OR (NOT wr.rolsuper AND (pg_has_role(wr.oid, 'USAGE') OR pg_has_role('pg_signal_backend', 'USAGE')))
 THEN pg_cancel_backend(w.pid) ELSE false END
 FROM pg_locks w
 JOIN pg_stat_activity wa ON wa.pid = w.pid
 JOIN pg_roles wr ON wr.oid = wa.usesysid
 WHERE w.locktype = 'advisory' AND NOT w.granted AND w.objsubid = 1 AND w.mode = 'ExclusiveLock'
 AND w.database = (SELECT oid FROM pg_database WHERE datname = current_database())
 AND w.classid::bigint = (($1::bigint >> 32) & 4294967295)
 AND w.objid::bigint = ($1::bigint & 4294967295)
 AND EXISTS (SELECT 1 FROM pg_stat_activity a
   WHERE a.datname = current_database() AND a.wait_event_type = 'Lock' AND a.wait_event = 'virtualxid'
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
// stop waits for in-flight queries, which share one advisorySweepTimeout, so the connection is free
// again when it returns; lost reports whether the watch saw the lock lost.
func guardAdvisoryLock(ctx context.Context, conn *sql.Conn, key int64, cancel context.CancelCauseFunc) (stop func() (lost bool)) {
	done := make(chan struct{})
	finished := make(chan struct{})
	var lostLock atomic.Bool
	go func() {
		defer close(finished)
		ticker := time.NewTicker(advisorySweepInterval)
		defer ticker.Stop()
		for awaitAdvisorySweep(ctx, done, ticker.C) {
			if err := sweepHeldAdvisoryLock(ctx, conn, key, done); err != nil {
				if ctx.Err() != nil {
					return // fn is being cancelled by its caller; that is not a lost lock
				}
				log.Error().Err(err).Int64("key", key).
					Msg("This session no longer holds its advisory lock; cancelling the work it guarded.")
				lostLock.Store(true)
				cancel(fmt.Errorf("%w: %v", ErrAdvisoryLockLost, err))
				return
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

func awaitAdvisorySweep(ctx context.Context, done <-chan struct{}, tick <-chan time.Time) bool {
	select {
	case <-done:
		return false
	case <-ctx.Done():
		return false
	case <-tick:
		return !advisoryGuardStopped(ctx, done)
	}
}

func advisoryGuardStopped(ctx context.Context, done <-chan struct{}) bool {
	select {
	case <-done:
		return true
	case <-ctx.Done():
		return true
	default:
		return false
	}
}

func sweepHeldAdvisoryLock(ctx context.Context, conn *sql.Conn, key int64, done <-chan struct{}) error {
	qctx, cancel := context.WithTimeout(ctx, advisorySweepTimeout)
	defer cancel()
	if err := checkAdvisoryLockHeld(qctx, conn, key); err != nil {
		return err
	}
	if advisoryGuardStopped(ctx, done) {
		return nil
	}
	if err := cancelBlockingAdvisoryWaiters(qctx, conn, key); err != nil {
		if advisoryGuardStopped(ctx, done) {
			return nil
		}
		log.Warn().Err(err).Int64("key", key).Msg("Could not look for sessions blocking on this advisory lock.")
		if err := qctx.Err(); err != nil {
			return err
		}
		if advisoryGuardStopped(ctx, done) {
			return nil // stop was asked for while logging: start nothing more on the connection
		}
		// A failed sweep can have cost the lock. Recheck within this tick's remaining budget.
		return checkAdvisoryLockHeld(qctx, conn, key)
	}
	return nil
}

func checkAdvisoryLockHeld(ctx context.Context, conn *sql.Conn, key int64) error {
	var held bool
	if err := conn.QueryRowContext(ctx, holdsAdvisoryLockStmt, key).Scan(&held); err != nil {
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
					"index build waited for it.")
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

// tryAdvisoryLock makes one attempt. Only the pinned variant exposes the
// session to work that could change its statement timeout.
func tryAdvisoryLock(ctx context.Context, conn *sql.Conn, key int64, statementTimeout *string) (bool, error) {
	var acquired bool
	var err error
	if statementTimeout == nil {
		err = conn.QueryRowContext(ctx, "SELECT pg_try_advisory_lock($1)", key).Scan(&acquired)
	} else {
		err = conn.QueryRowContext(ctx, "SELECT pg_try_advisory_lock($1), current_setting('statement_timeout')", key).
			Scan(&acquired, statementTimeout)
	}
	if err != nil {
		discardConn(conn) // PostgreSQL may have granted the lock before the error.
		return false, fmt.Errorf("try advisory lock: %w", err)
	}
	return acquired, nil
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

// releaseOrDiscard runs before conn.Close. Startup reports an unconfirmed
// release as lock loss. A periodic pass keeps its callback's result.
func releaseOrDiscard(conn *sql.Conn, key int64) error {
	released, err := releaseAdvisoryLock(conn, key)
	if err == nil && released {
		return nil
	}
	log.Warn().Err(err).Bool("released", released).Int64("key", key).
		Msg("Could not confirm the advisory lock's release; discarding its connection, which ends the session.")
	discardConn(conn)
	if err == nil {
		return errors.New("the session no longer held the lock at release")
	}
	return err
}

// discardConn makes conn's physical connection unusable to the pool: database/sql closes a
// connection whose Raw callback reports driver.ErrBadConn, which ends its session and every
// session-level lock with it. conn is closed afterwards; later calls on it fail.
func discardConn(conn *sql.Conn) {
	_ = conn.Raw(func(any) error { return driver.ErrBadConn })
}
