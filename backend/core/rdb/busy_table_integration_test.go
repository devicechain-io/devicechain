// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package rdb

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// A writer must never stand behind an installer that waits for a vacuum, for a
// transaction that has been open for a long time, or for longer than it has left.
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

	// refused runs an installation that cannot get its lock in budget, and requires that
	// writers never notice it.
	id := 4000
	refused := func(why string, budget time.Duration) {
		done := start(budget)
		for ; ; id++ {
			select {
			case err := <-done:
				require.ErrorIs(t, err, context.DeadlineExceeded, why)
				require.ErrorContains(t, err, table, why)
				return
			case <-time.After(2 * time.Millisecond):
				insert(id)
			}
		}
	}
	old := hold("INSERT INTO " + table + " VALUES (3000, 1)")
	refused("no wait fits in the time that is left", busyTableQuiet+2*time.Second)
	require.Eventually(t, func() bool {
		var stuck bool
		var busy bool
		return pool.Raw(busyTableHolders, busyTableLongestWait.Seconds(), table).Row().Scan(&busy, &stuck) == nil && stuck
	}, 15*time.Second, 50*time.Millisecond, "the holder never counted as long")
	refused("the holder has been open for too long", busyTableQuiet+6*time.Second)
	require.NoError(t, old.Rollback().Error)
	require.NoError(t, <-start(5*time.Second), "the table is free again")
}

// Transactions that start every second on sessions of their own keep the table held
// without a gap, and each time for longer than the gentle waits last. The installer must
// still get its lock inside its budget, no writer may fail, and none may wait for longer
// than the longest wait.
func TestAlterBusyTableOutlastsStaggeredWriters(t *testing.T) {
	for _, hold := range []time.Duration{2500 * time.Millisecond, 7 * time.Second} {
		t.Run(hold.String(), func(t *testing.T) {
			t.Parallel()
			pool := advisoryPool(t)
			conns, err := pool.DB()
			require.NoError(t, err)
			conns.SetMaxOpenConns(24)
			area := fmt.Sprintf("staggered-%d-%d", hold.Milliseconds(), time.Now().UnixNano())
			require.NoError(t, pool.Exec("CREATE SCHEMA "+QuoteIdentifier(area)).Error)
			t.Cleanup(func() { pool.Exec("DROP SCHEMA " + QuoteIdentifier(area) + " CASCADE") })
			createProbeTable(t, pool, area)
			table := QuoteIdentifier(area) + ".probe_rows"

			var wg sync.WaitGroup
			var mu sync.Mutex
			var failed error
			var worst time.Duration
			stop := make(chan struct{})
			finish := sync.OnceFunc(func() { close(stop); wg.Wait() })
			defer finish()
			wg.Go(func() {
				tick := time.NewTicker(time.Second)
				defer tick.Stop()
				for id := 5000; ; id++ {
					wg.Go(func() {
						err := pool.Transaction(func(tx *gorm.DB) error {
							begin := time.Now()
							err := tx.Exec("INSERT INTO "+table+" VALUES (?, 1)", id).Error
							mu.Lock()
							worst = max(worst, time.Since(begin))
							mu.Unlock()
							time.Sleep(hold)
							return err
						})
						mu.Lock()
						failed = errors.Join(failed, err)
						mu.Unlock()
					})
					select {
					case <-stop:
						return
					case <-tick.C:
					}
				}
			})
			overlap := int(math.Ceil(hold.Seconds()))
			require.Eventually(t, func() bool {
				var n int
				return pool.Raw("SELECT count(*) FROM pg_locks WHERE relation = CAST(? AS regclass) AND mode = 'RowExclusiveLock' AND granted", table).
					Scan(&n).Error == nil && n >= overlap
			}, 20*time.Second, 20*time.Millisecond, "%d transactions never held the table together", overlap)

			const budget = 40 * time.Second
			ctx, cancel := context.WithTimeout(context.Background(), budget)
			defer cancel()
			begin := time.Now()
			err = AlterBusyTable(ctx, pool, table, func(tx *gorm.DB) error {
				return tx.Exec("ALTER TABLE " + table + " SET (fillfactor = 90)").Error
			})
			took := time.Since(begin)
			finish()
			t.Logf("altered in %s of %s, longest write %s: %v", took.Round(time.Millisecond), budget, worst.Round(time.Millisecond), err)
			require.NoError(t, err)
			require.NoError(t, failed, "a writer failed")
			require.Less(t, worst, busyTableLongestWait+time.Second)
		})
	}
}
