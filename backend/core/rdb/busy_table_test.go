// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/rdb/sqlitetest"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type lateLockPool struct {
	gorm.ConnPool
	cancelAt  int
	firstErr  error
	repeat    bool
	attempts  int
	rollbacks int
}

func (p *lateLockPool) BeginTx(ctx context.Context, opts *sql.TxOptions) (gorm.ConnPool, error) {
	tx, err := p.ConnPool.(gorm.TxBeginner).BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &lateLockTx{Tx: tx, pool: p}, nil
}

type lateLockTx struct {
	gorm.Tx
	pool    *lateLockPool
	sets    int
	aborted bool
	attempt bool // It asked for the lock. The probe has a transaction of its own.
}

func (tx *lateLockTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	switch {
	case strings.HasPrefix(query, "ROLLBACK TO SAVEPOINT "):
		tx.aborted = false
	case tx.aborted:
		return nil, &pgconn.PgError{Code: "25P02", Message: "current transaction is aborted"}
	case strings.Contains(query, "; LOCK TABLE "):
		if !tx.attempt {
			tx.attempt = true
			tx.pool.attempts++
		}
		return driver.RowsAffected(0), nil
	case strings.HasPrefix(query, "SET LOCAL lock_timeout = "):
		tx.sets++
		if tx.sets == tx.pool.cancelAt && (tx.pool.attempts == 1 || tx.pool.repeat) {
			tx.aborted = true
			return nil, tx.pool.firstErr
		}
		return driver.RowsAffected(0), nil
	}
	return tx.Tx.ExecContext(ctx, query, args...)
}

func (tx *lateLockTx) Rollback() error {
	if tx.attempt {
		tx.pool.rollbacks++
	}
	return tx.Tx.Rollback()
}

func TestAlterBusyTableLateLockCancellation(t *testing.T) {
	for _, tc := range []struct {
		name, code string
		recover    bool
		exhaust    bool
		attempts   int
		rollbacks  int
	}{
		{name: "lock timeout", code: "55P03", attempts: 2, rollbacks: 1},
		{name: "statement canceled", code: "57014", attempts: 2, rollbacks: 1},
		{name: "deadlock", code: "40P01", attempts: 2, rollbacks: 1},
		{name: "other setting error", code: "42501", attempts: 1, rollbacks: 1},
		{name: "change error", attempts: 1, rollbacks: 1},
		{name: "savepoint recovery", code: "55P03", recover: true, attempts: 1},
		{name: "budget exhausted", code: "55P03", exhaust: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db := sqlitetest.OpenMemory(t, nil)
			require.NoError(t, db.Callback().Row().Before("gorm:row").Register("test:free", func(tx *gorm.DB) {
				tx.Statement.SQL.Reset()
				tx.Statement.SQL.WriteString("SELECT 0 AS busy, 0 AS stuck")
				tx.Statement.Vars = nil
			}))
			firstErr := &pgconn.PgError{Code: tc.code, Message: "setting lock timeout failed"}
			changeErr := &pgconn.PgError{Code: "42703", Message: "undefined column in change"}
			pool := &lateLockPool{ConnPool: db.Statement.ConnPool, cancelAt: 1, firstErr: firstErr, repeat: tc.exhaust}
			if tc.recover {
				pool.cancelAt = 2 // Let the callback create its savepoint before the cancellation.
			}
			if tc.code == "" {
				pool.cancelAt = 0
			}
			db.Statement.ConnPool = pool
			budget := time.Minute
			if tc.exhaust {
				budget = 650 * time.Millisecond
			}
			ctx := WithMigrationLockBudget(t.Context(), budget)
			err := AlterBusyTable(ctx, db, "a", func(tx *gorm.DB) error {
				if tc.recover {
					require.NoError(t, tx.SavePoint("before_change").Error)
					require.Equal(t, "25P02", SQLState(tx.Exec("SELECT 1").Error))
					return tx.RollbackTo("before_change").Error
				}
				if err := tx.Exec("SELECT 1").Error; err != nil {
					return err
				}
				if tc.code == "" {
					return changeErr
				}
				return nil
			})
			switch {
			case tc.exhaust:
				require.ErrorIs(t, err, context.DeadlineExceeded)
				require.ErrorIs(t, err, firstErr)
				require.Greater(t, pool.attempts, 1)
				require.Equal(t, pool.attempts, pool.rollbacks)
			case tc.code == "42501":
				require.ErrorIs(t, err, firstErr)
				require.ErrorContains(t, err, firstErr.Message)
			case tc.code == "":
				require.ErrorIs(t, err, changeErr)
			default:
				require.NoError(t, err)
			}
			if !tc.exhaust {
				require.Equal(t, tc.attempts, pool.attempts)
				require.Equal(t, tc.rollbacks, pool.rollbacks)
			}
		})
	}
}

func TestBusyTableLockOrder(t *testing.T) {
	// Writer order is deliberate, even when it isn't lexical.
	tables := []string{`"owner".z`, `"owner".a`}
	sql, err := busyTableLock(ShareRowExclusive, tables)
	require.NoError(t, err)
	require.Equal(t, `LOCK TABLE "owner".z, "owner".a IN SHARE ROW EXCLUSIVE MODE`, sql)
	sql, err = busyTableLock(AccessExclusive, tables[:1])
	require.NoError(t, err)
	require.Equal(t, `LOCK TABLE "owner".z IN ACCESS EXCLUSIVE MODE`, sql)
	_, err = busyTableLock(ShareRowExclusive, nil)
	require.Error(t, err)
	_, err = busyTableLock("ROW EXCLUSIVE", tables)
	require.Error(t, err)
}

func TestAlterBusyTablesCancellation(t *testing.T) {
	for _, cancelAt := range []string{"reset", "change"} {
		t.Run(cancelAt, func(t *testing.T) {
			db := sqlitetest.OpenMemory(t, nil)
			canceled := &pgconn.PgError{Code: "57014"}
			resets, changes := 0, 0
			// Keep SQLite's transactions, but report no holders and intercept
			// the PostgreSQL SET and LOCK statements.
			require.NoError(t, db.Callback().Row().Before("gorm:row").Register("test:free", func(tx *gorm.DB) {
				tx.Statement.SQL.Reset()
				tx.Statement.SQL.WriteString("SELECT 0 AS busy, 0 AS stuck")
				tx.Statement.Vars = nil
			}))
			require.NoError(t, db.Callback().Raw().Replace("gorm:raw", func(tx *gorm.DB) {
				if tx.Statement.SQL.String() == "SET LOCAL statement_timeout = DEFAULT" {
					resets++
					if cancelAt == "reset" && resets == 1 {
						tx.AddError(canceled)
					}
				}
			}))

			ctx := WithMigrationLockBudget(t.Context(), time.Minute)
			err := AlterBusyTables(ctx, db, ShareRowExclusive, []string{"a", "b"}, func(*gorm.DB) error {
				changes++
				if cancelAt == "change" && changes == 1 {
					return canceled
				}
				return nil
			})
			if cancelAt == "reset" {
				require.NoError(t, err)
				require.Equal(t, 2, resets)
			} else {
				require.Same(t, canceled, err)
				require.Equal(t, 1, resets)
			}
			require.Equal(t, 1, changes)
		})
	}
}
