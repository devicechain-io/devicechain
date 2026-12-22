// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"context"
	"errors"
	"fmt"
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
	// The wait in the lock queue doubles from the first to the longest. New writers
	// of the table stand behind it, so this is also the longest stall it causes.
	busyTableFirstWait   = 50 * time.Millisecond
	busyTableLongestWait = time.Second
)

// busyTableHolders reads who stands in the way of SHARE ROW EXCLUSIVE. Vacuum's
// mode is left out: AlterBusyTable handles it with a lock that writers do not feel.
// A transaction older than five seconds, or a prepared one, is not worth queueing
// for, since every writer would wait for it too.
const busyTableHolders = `SELECT count(*) > 0 AS busy,
 coalesce(bool_or(l.pid IS NULL OR a.xact_start < clock_timestamp() - interval '5 seconds'), false) AS stuck
 FROM pg_catalog.pg_locks l LEFT JOIN pg_catalog.pg_stat_activity a ON a.pid = l.pid
 WHERE l.locktype = 'relation' AND l.granted AND l.relation = CAST(? AS pg_catalog.regclass)
 AND l.database = (SELECT oid FROM pg_catalog.pg_database WHERE datname = current_database())
 AND l.mode IN ('RowExclusiveLock','ShareLock','ShareRowExclusiveLock','ExclusiveLock','AccessExclusiveLock')`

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
// finish and new ones stand behind it: a little longer each time, with a longer pause
// between two waits.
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
	var last error
	// The deadline can also land in the middle of a statement, whose own error does not
	// say which table was busy.
	expired := func(err error) error {
		return errors.Join(fmt.Errorf("no moment to alter %s between its writers: %w", table, ctx.Err()), err, last)
	}
	for {
		var holders struct{ Busy, Stuck bool }
		if err := db.Raw(busyTableHolders, table).Scan(&holders).Error; err != nil {
			if ctx.Err() != nil {
				return expired(err)
			}
			return errors.Join(err, last)
		}
		pause := 5*time.Millisecond + rand.N(5*time.Millisecond)
		queue := holders.Busy && !holders.Stuck && time.Since(start) > busyTableQuiet
		if !holders.Busy || queue {
			limit := busyTableFree
			if queue {
				limit, pause = wait, 4*wait
				log.Warn().Str("table", table).Dur("wait", wait).Msg("Table is written without a pause; queueing for its lock.")
				wait = min(2*wait, busyTableLongestWait)
			}
			err := db.Transaction(func(tx *gorm.DB) error {
				// Autovacuum gives way to a waiter only after deadlock_timeout. Wait for it
				// with its own mode, which does not stand in the way of a writer.
				if err := tx.Exec("SET LOCAL lock_timeout = '5s'; SET LOCAL statement_timeout = '10s'; LOCK TABLE " +
					table + " IN SHARE UPDATE EXCLUSIVE MODE").Error; err != nil {
					return err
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
			if err == nil || !(IsLockNotAvailable(err) || IsDeadlock(err)) {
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
