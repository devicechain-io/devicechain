// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
	"gorm.io/gorm"
)

const (
	// busyTableQuiet is how long AlterBusyTable only looks for a moment without
	// writers before it queues for one.
	busyTableQuiet = 3 * time.Second
	// busyTableFree is the longest wait when the table looked free.
	busyTableFree = 25 * time.Millisecond
	// The wait in the lock queue doubles from the first to the gentle limit. New writers
	// of the table stand behind it, so it is also the stall that they see.
	busyTableFirstWait  = 50 * time.Millisecond
	busyTableGentleWait = time.Second
	// Late in the budget it goes on to 2, 4 and 8 seconds.
	busyTableLongestWait  = 8 * time.Second
	busyTableLongestPause = 4 * busyTableGentleWait
	// busyTableLadder is what those waits take with the pauses between them, after a
	// gentle wait and pause that have just begun, and with time for the change itself.
	busyTableLadder = 30 * time.Second
	// busyTableMargin is what must be left of the budget after a wait.
	busyTableMargin = time.Second
	// A transaction that has been open for longer than this is not worth queueing for,
	// since every writer would wait for it too. Late in the budget the limit is
	// busyTableLongestWait.
	busyTableLongHolder = 5 * time.Second

	inFailedSQLTransaction = "25P02"
)

// busyTableProbe reads who stands in the way of SHARE ROW EXCLUSIVE. Vacuum's
// mode is left out: AlterBusyTable handles it with a lock that writers do not feel.
// A prepared transaction has no end in sight, so it counts as stuck at any age.
//
// A transaction that began while the last attempt held writers back is as old as the end
// of that attempt. The wait was the installer's doing, and counting it would make every
// writer look stuck after a long wait, which costs the next one its turn. The parameters
// are the seconds since that attempt queued and since it let go (-1 without one), and the
// age limit. Seconds, because the two clocks need not agree.
//
// 🔴 PostgreSQL shows a session's age only to a role with the privileges of the login that opened
// it. A service whose login acts as its schema's owner would see none of its own pods' ages, so
// readBusyTable reads as the login itself. A session of any other login (the tenant purge, dcctl)
// still has no age: that is unknown, which is neither stuck nor known to be brief.
const busyTableProbe = `SELECT count(*) > 0 AS busy,
 coalesce(bool_or(l.pid IS NULL OR CASE WHEN a.age <= CAST(? AS float8) THEN least(a.age, CAST(? AS float8)) ELSE a.age END > CAST(? AS float8)), false) AS stuck,
 coalesce(bool_or(l.pid IS NOT NULL AND a.age IS NULL), false) AS unknown
 FROM pg_catalog.pg_locks l LEFT JOIN (SELECT pid, CAST(extract(epoch FROM clock_timestamp() - xact_start) AS float8) AS age
  FROM pg_catalog.pg_stat_activity) a ON a.pid = l.pid
 WHERE l.locktype = 'relation' AND l.granted AND l.relation = CAST(? AS pg_catalog.regclass)
 AND l.database = (SELECT oid FROM pg_catalog.pg_database WHERE datname = current_database())
 AND l.mode IN (`

const busyTableConflicts = `'RowExclusiveLock','ShareLock','ShareRowExclusiveLock','ExclusiveLock','AccessExclusiveLock')`

const busyTableHolders = busyTableProbe + busyTableConflicts

// A lock attempt that ran out of time or no longer fits after the vacuum wait.
var errBusyTableLate = errors.New("out of time for this lock attempt")

type busyTableHolding struct{ Busy, Stuck, Unknown bool }

func readBusyTable(db *gorm.DB, probe, table string, began, ended, long float64) (h busyTableHolding, err error) {
	tx := db.Begin()
	if tx.Error != nil {
		return h, tx.Error
	}
	// It only reads. A COMMIT here would look like one of the migration's own.
	defer tx.Rollback()
	if tx.Name() == "postgres" { // Not the SQLite of the unit tests.
		// Resolved first: the login itself may have no USAGE on the schema. A regclass also reads
		// as its number.
		if err := tx.Raw("SELECT CAST(CAST(CAST(? AS pg_catalog.regclass) AS pg_catalog.oid) AS text)", table).Scan(&table).Error; err != nil {
			return h, err
		}
		if err := tx.Exec("SET LOCAL ROLE NONE").Error; err != nil {
			return h, err
		}
	}
	err = tx.Raw(probe, began, ended, long, table).Scan(&h).Error
	return h, err
}

type migrationLockKey struct{}

// WithMigrationLockBudget gives one serial migration chain a cumulative
// allowance for probing, failed lock attempts and backing off. The parent context still
// cancels all work on shutdown or loss of the migration advisory lock.
func WithMigrationLockBudget(ctx context.Context, budget time.Duration) context.Context {
	return context.WithValue(ctx, migrationLockKey{}, &budget)
}

// AlterBusyTable runs change in a transaction that holds table in SHARE ROW
// EXCLUSIVE mode, the level CREATE TRIGGER takes, while other sessions keep writing
// the table. A successful change and its commit spend no lock budget.
// An explicit caller deadline still bounds the entire operation.
//
// change must be safe to repeat. Use only tx and leave no external side effects.
// A lock timeout or deadlock in change rolls back the whole transaction and
// charges the failed attempt before retrying. Prefer one table per commit.
// For an atomic change, name all busy tables in AlterBusyTables when possible.
// An implicit lock (e.g. the other end of a foreign key) can still deadlock.
//
// It first looks for a moment without writers and takes the lock then, which stalls
// nobody. Under constant overlapping writes there is no such moment, so after
// busyTableQuiet it waits in the queue, where the writers already in progress must
// finish and new ones stand behind it: 50 ms, doubling to 1 s, with a pause of four
// times the wait after each.
//
// Transactions that overlap for longer than a second can defeat all of those waits. In
// the second half of the budget, or earlier if the longer waits would not fit in it,
// the wait goes on to 2, 4 and 8 s with the same 4 s pause. While it queues no new
// writer gets in, so given 33 s or more it gets its lock from any set of writers whose
// transactions each finish within 8 s and do not wait for one another. The price is that
// in the extreme case one write stalls for up to 8 s, once per table, where the upgrade
// would otherwise fail. A writer with a shorter lock_timeout
// of its own fails with lock_not_available instead. Without a budget or deadline
// the wait stays at 1 s.
//
// That limit covers the whole attempt. Locks that change takes itself, such as the
// other end of a foreign key, get what the first wait left of it, and at least 50 ms. So
// a writer never waits once for the table and then as long again for the next one. If
// too little was left, the attempt rolls back and a later one goes on. What the limit
// does not cover is the time that change and its commit need to run, and a single
// statement that waits for two locks: PostgreSQL applies lock_timeout to each.
//
// This progress guarantee is for a single table. AlterBusyTables shares
// each wait across all its tables. Independently busy tables can take
// longer in total than the last step even when each would fit alone.
//
// It refuses a caller's open transaction, which would keep every lock it took until
// that transaction ends. Each wait in the queue is logged with the table and its limit.
//
// table is a quoted, schema-qualified name from the caller's code, never input.
func AlterBusyTable(ctx context.Context, db *gorm.DB, table string, change func(tx *gorm.DB) error) error {
	return AlterBusyTables(ctx, db, ShareRowExclusive, []string{table}, change)
}

// BusyTableMode is the strongest lock the DDL needs.
type BusyTableMode string

const (
	ShareRowExclusive BusyTableMode = "SHARE ROW EXCLUSIVE"
	AccessExclusive   BusyTableMode = "ACCESS EXCLUSIVE"
)

func busyTableLock(mode BusyTableMode, tables []string) (string, error) {
	if len(tables) == 0 || (mode != ShareRowExclusive && mode != AccessExclusive) {
		return "", errors.New("missing busy tables or unsupported lock mode")
	}
	return fmt.Sprintf("LOCK TABLE %s IN %s MODE", strings.Join(tables, ", "), mode), nil
}

// AlterBusyTables uses AlterBusyTable's waiting ladder for an atomic change to
// several tables, or for DDL that must also drain readers.
// Supply quoted, schema-qualified constants in the order live writers acquire
// them. Use separate AlterBusyTable calls whenever a partial install is safe.
// One LOCK statement bounds the whole queue wait. A retry starts only after
// rollback has released every lock, including the vacuum locks.
func AlterBusyTables(ctx context.Context, db *gorm.DB, mode BusyTableMode, tables []string, change func(*gorm.DB) error) error {
	lock, err := busyTableLock(mode, tables)
	if err != nil {
		return err
	}
	table := strings.Join(tables, ", ")
	probe := busyTableHolders
	if mode == AccessExclusive {
		probe = busyTableProbe + "'AccessShareLock','RowShareLock'," + busyTableConflicts
	}
	if _, open := db.Statement.ConnPool.(gorm.TxCommitter); open {
		return fmt.Errorf("altering %s between its writers needs a transaction of its own, not the caller's", table)
	}
	// Begin and commit on the caller's context. A deadline on BeginTx
	// would let database/sql roll back a change after it had its locks.
	db = db.WithContext(ctx)
	start, wait := time.Now(), busyTableFirstWait
	var acquired time.Time
	if remaining, ok := ctx.Value(migrationLockKey{}).(*time.Duration); ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, *remaining)
		defer func() {
			cancel()
			if acquired.IsZero() {
				acquired = time.Now()
			}
			*remaining -= acquired.Sub(start)
		}()
	}
	probes := db.WithContext(ctx)
	fits := func(time.Duration) bool { return true }
	gentle := time.Duration(math.MaxInt64)
	if end, ok := ctx.Deadline(); ok {
		fits = func(wait time.Duration) bool { return time.Until(end) > wait+busyTableMargin }
		gentle = end.Sub(start) / 2
		if spare := end.Sub(start) - busyTableLadder; spare >= busyTableQuiet {
			gentle = min(gentle, spare)
		}
	}
	var last error
	var heldFrom, heldTo time.Time
	// The deadline can also land in the middle of a statement, whose own error does not
	// say which table was busy.
	expired := func(err error) error {
		return errors.Join(fmt.Errorf("no moment to alter %s between its writers: %w", table, ctx.Err()), err, last)
	}
	for {
		longest, longHolder := busyTableGentleWait, busyTableLongHolder
		if time.Since(start) > gentle {
			longest, longHolder = busyTableLongestWait, busyTableLongestWait
			wait = max(wait, 2*busyTableGentleWait)
		}
		var busy, stuck, unknown bool
		began, ended := -1.0, -1.0
		if !heldFrom.IsZero() {
			began, ended = time.Since(heldFrom).Seconds(), time.Since(heldTo).Seconds()
		}
		for _, name := range tables {
			holders, err := readBusyTable(probes, probe, name, began, ended, longHolder.Seconds())
			if err != nil {
				if ctx.Err() != nil {
					return expired(err)
				}
				return errors.Join(err, last)
			}
			busy, stuck, unknown = busy || holders.Busy, stuck || holders.Stuck, unknown || holders.Unknown
		}
		if unknown {
			// One of the holders may never finish. Do not stall writers for longer than the gentle wait.
			longest, wait = busyTableGentleWait, min(wait, busyTableGentleWait)
		}
		pause := 5*time.Millisecond + rand.N(5*time.Millisecond)
		queue := busy && !stuck && time.Since(start) > busyTableQuiet && fits(wait)
		if !busy || queue {
			limit := busyTableFree
			if queue {
				limit = wait
				log.Warn().Str("table", table).Str("wait", wait.String()).Bool("escalated", wait > busyTableGentleWait).Bool("holder_age_unknown", unknown).
					Msg("Queueing for a busy table lock. Conflicting reads or writes will wait.")
			}
			var callbackConflict bool
			var queued time.Time
			err := db.Transaction(func(tx *gorm.DB) error {
				// Autovacuum gives way to a waiter only after deadlock_timeout. Wait for it
				// with its own mode, which does not stand in the way of a writer.
				locking := tx.WithContext(ctx)
				if err := locking.Exec("SET LOCAL lock_timeout = '5s'; LOCK TABLE " +
					table + " IN SHARE UPDATE EXCLUSIVE MODE").Error; err != nil {
					return err
				}
				if queue && !fits(limit) {
					return errBusyTableLate
				}
				// lock_timeout applies per relation. Bound their sum too, without
				// treating a canceled statement in change itself as a retry.
				if len(tables) > 1 {
					if err := locking.Exec(fmt.Sprintf("SET LOCAL statement_timeout = %d", limit.Milliseconds())).Error; err != nil {
						return err
					}
				}
				queued = time.Now()
				lockErr := locking.Exec(fmt.Sprintf("SET LOCAL lock_timeout = %d; ", limit.Milliseconds()) + lock).Error
				if lockErr == nil && len(tables) > 1 {
					// A timeout racing with the lock grant can cancel the reset instead.
					lockErr = locking.Exec("SET LOCAL statement_timeout = DEFAULT").Error
				}
				if lockErr != nil {
					if len(tables) > 1 && IsStatementCanceled(lockErr) {
						return errors.Join(errBusyTableLate, lockErr)
					}
					return lockErr
				}
				// A quiet primary table says nothing about the other end of
				// an FK. The locks of change share this step's wait with the
				// one above, capped by the remaining balance.
				until := queued.Add(wait)
				if end, ok := ctx.Deadline(); ok {
					if time.Until(end) < time.Millisecond {
						return errBusyTableLate
					}
					if end.Before(until) {
						until = end
					}
				}
				conn, ok := tx.Statement.ConnPool.(gorm.Tx)
				if !ok {
					return fmt.Errorf("altering %s: cannot bound the lock waits of a %T", table, tx.Statement.ConnPool)
				}
				bounded := &sharedLockWait{Tx: conn, until: until}
				tx.Statement.ConnPool = bounded
				acquired = time.Now()
				err := change(tx)
				if SQLState(err) == inFailedSQLTransaction && bounded.limitErr != nil {
					err = fmt.Errorf("setting lock_timeout: %w (change failed: %w)", bounded.limitErr, err)
					callbackConflict = IsStatementCanceled(err)
				}
				callbackConflict = callbackConflict || IsLockNotAvailable(err) || IsDeadlock(err)
				return err
			})
			if !queued.IsZero() {
				heldFrom, heldTo = queued, time.Now()
			}
			if callbackConflict {
				// Transaction has rolled back. Charge the failed callback
				// even if the next probe expires.
				acquired = time.Time{}
			}
			if !acquired.IsZero() {
				if err != nil && db.Statement.Context.Err() != nil {
					return expired(err)
				}
				return err
			}
			if err != nil && ctx.Err() != nil {
				return expired(err)
			}
			if err == nil || !(callbackConflict || IsLockNotAvailable(err) || IsDeadlock(err) || errors.Is(err, errBusyTableLate)) {
				return err
			}
			if queue || callbackConflict {
				pause = min(4*wait, busyTableLongestPause)
				wait = min(2*wait, longest)
			}
			last = err
		}
		select {
		case <-ctx.Done():
			return expired(nil)
		case <-time.After(pause):
		}
	}
}

// sharedLockWait gives each statement of a change the part of its attempt's lock wait
// that is left when the statement starts. A fixed lock_timeout would start again
// for every lock, while writers stand behind the first one all the time.
type sharedLockWait struct {
	gorm.Tx
	until    time.Time
	limitErr error
}

// limit records the error and lets the next statement run. In particular, ROLLBACK TO
// SAVEPOINT must reach the server even when the transaction is aborted.
func (s *sharedLockWait) limit(ctx context.Context) {
	left := max(time.Until(s.until), busyTableFirstWait)
	_, err := s.Tx.ExecContext(ctx, fmt.Sprintf("SET LOCAL lock_timeout = %d", left.Milliseconds()))
	// Keep the error that aborted the transaction. A successful SET after
	// savepoint recovery clears it.
	if SQLState(err) != inFailedSQLTransaction {
		s.limitErr = err
	}
}

func (s *sharedLockWait) PrepareContext(ctx context.Context, query string) (*sql.Stmt, error) {
	s.limit(ctx)
	return s.Tx.PrepareContext(ctx, query)
}

func (s *sharedLockWait) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	s.limit(ctx)
	return s.Tx.ExecContext(ctx, query, args...)
}

func (s *sharedLockWait) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	s.limit(ctx)
	return s.Tx.QueryContext(ctx, query, args...)
}

func (s *sharedLockWait) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	s.limit(ctx)
	return s.Tx.QueryRowContext(ctx, query, args...)
}
