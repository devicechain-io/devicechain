// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// The driver deliberately leaves its session open on a query timeout. This lets
// the test distinguish an explicit discard from returning a connection to the pool.
type advisoryTestDriver struct {
	query  func(context.Context, string) (driver.Rows, error)
	closed bool
}

func (d *advisoryTestDriver) Connect(context.Context) (driver.Conn, error) { return d, nil }
func (d *advisoryTestDriver) Driver() driver.Driver                        { return nil }
func (d *advisoryTestDriver) Close() error {
	d.closed = true
	return nil
}
func (d *advisoryTestDriver) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("unexpected prepare")
}
func (d *advisoryTestDriver) Begin() (driver.Tx, error) {
	return nil, errors.New("unexpected begin")
}
func (d *advisoryTestDriver) QueryContext(ctx context.Context, stmt string, _ []driver.NamedValue) (driver.Rows, error) {
	return d.query(ctx, stmt)
}

type advisoryTestRows struct {
	columns []string
	values  [][]driver.Value
}

func (r *advisoryTestRows) Columns() []string { return r.columns }
func (r *advisoryTestRows) Close() error      { return nil }
func (r *advisoryTestRows) Next(dest []driver.Value) error {
	if len(r.values) == 0 {
		return io.EOF
	}
	copy(dest, r.values[0])
	r.values = r.values[1:]
	return nil
}

func advisoryTestConn(t *testing.T, d *advisoryTestDriver) *sql.Conn {
	t.Helper()
	pool := sql.OpenDB(d)
	conn, err := pool.Conn(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = conn.Close()
		_ = pool.Close()
	})
	return conn
}

func TestAdvisoryAcquireTimeoutDiscardsSession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &advisoryTestDriver{query: func(ctx context.Context, stmt string) (driver.Rows, error) {
			if stmt != "SELECT pg_try_advisory_lock($1)" {
				return nil, fmt.Errorf("unexpected acquire query: %s", stmt)
			}
			<-ctx.Done()
			return nil, ctx.Err()
		}}
		pool := sql.OpenDB(d)
		defer pool.Close()
		db, err := gorm.Open(postgres.New(postgres.Config{Conn: pool}), &gorm.Config{DisableAutomaticPing: true})
		require.NoError(t, err)
		ctx, cancel := context.WithTimeout(t.Context(), 2*advisorySweepTimeout)
		defer cancel()
		started := time.Now()
		err = (&RdbManager{Database: db}).WithAdvisoryLock(ctx, 1, func(context.Context) error {
			t.Error("work ran after an unconfirmed acquire")
			return nil
		})
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.Equal(t, advisorySweepTimeout, time.Since(started))
		require.True(t, d.closed, "the timed-out session was returned to the pool")
	})
}

func TestAdvisorySweepSkipsReadyTickAfterStop(t *testing.T) {
	done := make(chan struct{})
	close(done)
	// Both cases are ready. Cover the select's tick choice as well as its done choice.
	for range 64 {
		tick := make(chan time.Time, 1)
		tick <- time.Now()
		require.False(t, awaitAdvisorySweep(t.Context(), done, tick))
	}
}

func TestAdvisoryGuardStopSkipsRecheckAfterFailedSweep(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		sweeping := make(chan struct{})
		checks := 0
		d := &advisoryTestDriver{query: func(ctx context.Context, stmt string) (driver.Rows, error) {
			if stmt == holdsAdvisoryLockStmt {
				checks++
				return &advisoryTestRows{columns: []string{"held"}, values: [][]driver.Value{{true}}}, nil
			}
			if stmt != cancelBlockingWaitersStmt {
				return nil, fmt.Errorf("unexpected guard query: %s", stmt)
			}
			close(sweeping)
			time.Sleep(advisorySweepTimeout - time.Second)
			return nil, errors.New("planted sweep failure")
		}}
		ctx, cancel := context.WithCancelCause(t.Context())
		defer cancel(nil)
		stop := guardAdvisoryLock(ctx, advisoryTestConn(t, d), 1, cancel)
		select {
		case <-sweeping:
		case <-time.After(2 * advisorySweepTimeout):
			t.Fatal("guard never swept")
		}
		started := time.Now()
		require.False(t, stop())
		require.LessOrEqual(t, time.Since(started), advisorySweepTimeout)
		require.Equal(t, 1, checks, "the failed sweep must not start another query after stop")
	})
}

func TestAdvisoryGuardBoundsCheckAndSweepTogether(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &advisoryTestDriver{query: func(ctx context.Context, stmt string) (driver.Rows, error) {
			if stmt == holdsAdvisoryLockStmt {
				time.Sleep(2 * time.Second)
				return &advisoryTestRows{columns: []string{"held"}, values: [][]driver.Value{{true}}}, nil
			}
			if stmt != cancelBlockingWaitersStmt {
				return nil, fmt.Errorf("unexpected guard query: %s", stmt)
			}
			<-ctx.Done()
			return nil, ctx.Err()
		}}
		parent, finish := context.WithTimeout(t.Context(), 3*advisorySweepTimeout)
		defer finish()
		ctx, cancel := context.WithCancelCause(parent)
		defer cancel(nil)
		started := time.Now()
		stop := guardAdvisoryLock(ctx, advisoryTestConn(t, d), 1, cancel)
		<-ctx.Done()
		require.True(t, stop())
		require.ErrorIs(t, context.Cause(ctx), ErrAdvisoryLockLost)
		require.Equal(t, advisorySweepInterval+advisorySweepTimeout, time.Since(started))
	})
}

func TestAdvisorySweepFiltersWaitsAndLogsPerWaiter(t *testing.T) {
	// The tagged Postgres test exercises signaling permissions on real sessions.
	require.Contains(t, cancelBlockingWaitersStmt, "THEN pg_cancel_backend(w.pid) ELSE false END")
	require.Contains(t, cancelBlockingWaitersStmt, "w.database = (SELECT oid FROM pg_database WHERE datname = current_database())")
	require.Contains(t, cancelBlockingWaitersStmt, "a.datname = current_database()")
	require.Contains(t, cancelBlockingWaitersStmt, "w.mode = 'ExclusiveLock'")

	logs := logSink.Capture(t)
	d := &advisoryTestDriver{query: func(_ context.Context, stmt string) (driver.Rows, error) {
		if stmt != cancelBlockingWaitersStmt {
			return nil, fmt.Errorf("unexpected sweep query: %s", stmt)
		}
		return &advisoryTestRows{columns: []string{"pid", "cancelled"}, values: [][]driver.Value{
			{int64(11), false},
			{int64(12), true},
		}}, nil
	}}
	require.NoError(t, cancelBlockingAdvisoryWaiters(t.Context(), advisoryTestConn(t, d), 1))
	messages := advisoryWaiterMessages(t, logs.String())
	require.Contains(t, messages[11], "Could not cancel a session")
	require.Equal(t, "Cancelled a session waiting for this advisory lock the blocking way while a concurrent index build waited for it.", messages[12])
}

func advisoryWaiterMessages(t *testing.T, logs string) map[int]string {
	t.Helper()
	messages := make(map[int]string)
	for line := range strings.SplitSeq(strings.TrimSpace(logs), "\n") {
		if line == "" {
			continue
		}
		var event struct {
			PID     int    `json:"pid"`
			Message string `json:"message"`
		}
		require.NoError(t, json.Unmarshal([]byte(line), &event))
		messages[event.PID] = event.Message
	}
	return messages
}

func TestWithAdvisoryLockPreservesLockLossAndCallbackError(t *testing.T) {
	workErr := errors.New("work failed")
	for _, tc := range []struct {
		name   string
		unlock error
	}{
		{"unlock error", errors.New("release failed")},
		{"not held", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := &advisoryTestDriver{query: func(_ context.Context, stmt string) (driver.Rows, error) {
				switch stmt {
				case "SELECT pg_try_advisory_lock($1)":
					return &advisoryTestRows{columns: []string{"held"}, values: [][]driver.Value{{true}}}, nil
				case "SELECT pg_advisory_unlock($1)":
					if tc.unlock != nil {
						return nil, tc.unlock
					}
					return &advisoryTestRows{columns: []string{"released"}, values: [][]driver.Value{{false}}}, nil
				default:
					return nil, fmt.Errorf("unexpected query: %s", stmt)
				}
			}}
			pool := sql.OpenDB(d)
			defer pool.Close()
			db, err := gorm.Open(postgres.New(postgres.Config{Conn: pool}), &gorm.Config{DisableAutomaticPing: true})
			require.NoError(t, err)
			err = (&RdbManager{Database: db}).WithAdvisoryLock(t.Context(), 1, func(context.Context) error {
				return workErr
			})
			require.ErrorIs(t, err, workErr)
			require.ErrorIs(t, err, ErrAdvisoryLockLost)
			if tc.unlock != nil {
				require.ErrorIs(t, err, tc.unlock)
			}
			require.True(t, d.closed, "unconfirmed release returned the connection to the pool")
		})
	}
}
