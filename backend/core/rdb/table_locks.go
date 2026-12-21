// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"slices"
	"time"

	"gorm.io/gorm"
)

// TableLockWait is how long Acquire waits for the one table it may wait for. The
// request stalls new writers of that table behind it, so it stays short.
const TableLockWait = 200 * time.Millisecond

// TableLocks takes every table lock a migration needs before its first change, so
// it cannot deadlock with live transactions whatever order they use their tables
// in: it never waits while it holds a lock.
//
// NOWAIT alone would rarely succeed on a busy table, where some short writer
// almost always holds ROW EXCLUSIVE. Acquire therefore waits briefly for one
// table, before it holds anything, and takes the rest NOWAIT. A table that was
// busy becomes the one the next attempt waits for.
//
// Keep one value across the attempts of a migration, and retry the WHOLE
// transaction while IsLockNotAvailable reports the error, a bounded number of
// times. Not safe for concurrent use.
type TableLocks struct {
	// Tables are quoted, schema-qualified names. The caller's code names them;
	// they are never input.
	Tables []string
	busy   string
}

// Acquire locks the tables in SHARE ROW EXCLUSIVE mode, the level CREATE TRIGGER
// takes. It must be the first statement of the transaction that takes a lock, and
// it leaves lock_timeout set for the rest of that transaction.
func (l *TableLocks) Acquire(tx *gorm.DB) error {
	if err := tx.Exec("SELECT pg_catalog.set_config('lock_timeout', ?, true)", TableLockWait.String()).Error; err != nil {
		return err
	}
	for i, table := range l.order() {
		stmt := "LOCK TABLE " + table + " IN SHARE ROW EXCLUSIVE MODE"
		if i > 0 {
			stmt += " NOWAIT"
		}
		if err := tx.Exec(stmt).Error; err != nil {
			l.busy = table
			return err
		}
	}
	return nil
}

// order puts the table that was busy last time first.
func (l *TableLocks) order() []string {
	i := slices.Index(l.Tables, l.busy)
	if i <= 0 {
		return l.Tables
	}
	return slices.Concat(l.Tables[i:i+1], l.Tables[:i], l.Tables[i+1:])
}
