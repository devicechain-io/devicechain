// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package rdb

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// A writer must never stand behind an installer that waits for a vacuum or for a
// transaction that has been open for a long time.
func TestAlterBusyTableDoesNotQueueBehindLongHolders(t *testing.T) {
	pool := advisoryPool(t)
	area := fmt.Sprintf("busy-table-%d", time.Now().UnixNano())
	require.NoError(t, pool.Exec("CREATE SCHEMA "+QuoteIdentifier(area)).Error)
	t.Cleanup(func() { pool.Exec("DROP SCHEMA " + QuoteIdentifier(area) + " CASCADE") })
	createProbeTable(t, pool, area)
	table := QuoteIdentifier(area) + ".probe_rows"
	hold := func(stmt string) *gorm.DB {
		tx := pool.Begin()
		require.NoError(t, tx.Error)
		t.Cleanup(func() { tx.Rollback() })
		require.NoError(t, tx.Exec(stmt).Error)
		return tx
	}
	start := func(limit time.Duration) <-chan error {
		done := make(chan error, 1)
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), limit)
			defer cancel()
			done <- AlterBusyTable(ctx, pool, table, func(tx *gorm.DB) error {
				return tx.Exec("ALTER TABLE " + table + " SET (fillfactor = 90)").Error
			})
		}()
		return done
	}
	insert := func(id int) {
		require.NoError(t, pool.Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec("SET LOCAL lock_timeout = '1ms'").Error; err != nil {
				return err
			}
			return tx.Exec("INSERT INTO "+table+" VALUES (?, 1)", id).Error
		}), "a writer waited behind the installer")
	}

	open := pool.Begin()
	require.NoError(t, open.Error)
	err := AlterBusyTable(t.Context(), open, table, func(*gorm.DB) error { return nil })
	require.NoError(t, open.Rollback().Error)
	require.ErrorContains(t, err, "a transaction of its own")

	vacuum := hold("LOCK TABLE " + table + " IN SHARE UPDATE EXCLUSIVE MODE")
	done := start(20 * time.Second)
	require.Eventually(t, func() bool {
		var n int
		return pool.Raw("SELECT count(*) FROM pg_locks WHERE relation = CAST(? AS regclass) AND NOT granted", table).Scan(&n).Error == nil && n == 1
	}, 5*time.Second, 5*time.Millisecond, "the installer did not reach the vacuum's lock")
	insert(2001)
	require.NoError(t, vacuum.Rollback().Error)
	require.NoError(t, <-done)

	// A deadline that lands inside a statement names the table too.
	slow, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	err = AlterBusyTable(slow, pool, table, func(tx *gorm.DB) error { return tx.Exec("SELECT pg_sleep(5)").Error })
	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.ErrorContains(t, err, table)

	old := hold("INSERT INTO " + table + " VALUES (3000, 1)")
	require.Eventually(t, func() bool {
		var stuck bool
		var busy bool
		return pool.Raw(busyTableHolders, table).Row().Scan(&busy, &stuck) == nil && stuck
	}, 10*time.Second, 50*time.Millisecond, "the holder never counted as long")
	done = start(busyTableQuiet + 2*time.Second)
	for id := 4000; ; id++ {
		select {
		case err := <-done:
			require.ErrorIs(t, err, context.DeadlineExceeded)
			require.ErrorContains(t, err, table)
			require.NoError(t, old.Rollback().Error)
			require.NoError(t, <-start(5*time.Second), "the table is free again")
			return
		case <-time.After(2 * time.Millisecond):
			insert(id)
		}
	}
}
