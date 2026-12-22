// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"context"
	"errors"
	"fmt"
	"math"
	"math/rand/v2"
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
)

// busyTableHolders reads who stands in the way of SHARE ROW EXCLUSIVE. Vacuum's
// mode is left out: AlterBusyTable handles it with a lock that writers do not feel.
// A prepared transaction has no end in sight, so it counts as stuck at any age.
const busyTableHolders = `SELECT count(*) > 0 AS busy,
 coalesce(bool_or(l.pid IS NULL OR a.xact_start < clock_timestamp() - ? * interval '1 second'), false) AS stuck
 FROM pg_catalog.pg_locks l LEFT JOIN pg_catalog.pg_stat_activity a ON a.pid = l.pid
 WHERE l.locktype = 'relation' AND l.granted AND l.relation = CAST(? AS pg_catalog.regclass)
 AND l.database = (SELECT oid FROM pg_catalog.pg_database WHERE datname = current_database())
 AND l.mode IN ('RowExclusiveLock','ShareLock','ShareRowExclusiveLock','ExclusiveLock','AccessExclusiveLock')`

// errBusyTableLate ends an attempt whose wait would no longer fit in the budget.
var errBusyTableLate = errors.New("too little time is left to wait for the table's lock")

// AlterBusyTable runs change in a transaction that holds table in SHARE ROW
// EXCLUSIVE mode, the level CREATE TRIGGER takes, while other sessions keep writing
// the table. ctx bounds the whole of it.
//
// change must lock no other table that live transactions write. The transaction then
// holds nothing that a waiting writer needs, so it cannot deadlock, whatever order the
// writers use their tables in. A migration with several tables calls it once per
// table, commits each, and skips the finished ones when it runs again.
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
// would otherwise fail. A writer with a shorter lock_timeout of its own fails with
// lock_not_available instead. No wait starts that could outlast the
// budget. Without a deadline on ctx there is no second half, and the wait stays at 1 s.
//
// It refuses a caller's open transaction, which would keep every lock it took until
// that transaction ends. Each wait in the queue is logged with the table and its limit.
//
// table is a quoted, schema-qualified name from the caller's code, never input.
func AlterBusyTable(ctx context.Context, db *gorm.DB, table string, change func(tx *gorm.DB) error) error {
	if _, open := db.Statement.ConnPool.(gorm.TxCommitter); open {
		return fmt.Errorf("altering %s between its writers needs a transaction of its own, not the caller's", table)
	}
	db = db.WithContext(ctx)
	start, wait := time.Now(), busyTableFirstWait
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
		var holders struct{ Busy, Stuck bool }
		if err := db.Raw(busyTableHolders, longHolder.Seconds(), table).Scan(&holders).Error; err != nil {
			if ctx.Err() != nil {
				return expired(err)
			}
			return errors.Join(err, last)
		}
		pause := 5*time.Millisecond + rand.N(5*time.Millisecond)
		queue := holders.Busy && !holders.Stuck && time.Since(start) > busyTableQuiet && fits(wait)
		if !holders.Busy || queue {
			limit := busyTableFree
			if queue {
				limit, pause = wait, min(4*wait, busyTableLongestPause)
				log.Warn().Str("table", table).Str("wait", wait.String()).Bool("escalated", wait > busyTableGentleWait).
					Msg("Table is written without a pause; queueing for its lock. New writes to it wait meanwhile.")
				wait = min(2*wait, longest)
			}
			err := db.Transaction(func(tx *gorm.DB) error {
				// Autovacuum gives way to a waiter only after deadlock_timeout. Wait for it
				// with its own mode, which does not stand in the way of a writer.
				if err := tx.Exec("SET LOCAL lock_timeout = '5s'; SET LOCAL statement_timeout = '10s'; LOCK TABLE " +
					table + " IN SHARE UPDATE EXCLUSIVE MODE").Error; err != nil {
					return err
				}
				if queue && !fits(limit) {
					return errBusyTableLate
				}
				if err := tx.Exec(fmt.Sprintf("SET LOCAL lock_timeout = %d; LOCK TABLE %s IN SHARE ROW EXCLUSIVE MODE",
					limit.Milliseconds(), table)).Error; err != nil {
					return err
				}
				return change(tx)
			})
			if err != nil && ctx.Err() != nil {
				return expired(err)
			}
			if err == nil || !(IsLockNotAvailable(err) || IsDeadlock(err) || errors.Is(err, errBusyTableLate)) {
				return err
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
