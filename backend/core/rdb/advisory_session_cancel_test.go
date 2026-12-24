// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"

	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// A pass that runs on the lock's own session meets cancellation on that session. A driver
// reports a statement it was never allowed to send as a bad connection, and database/sql
// does not retry on a pinned session; the caller must still be told the pass was cancelled,
// and shutdown must not be counted as a lost lock.
func TestSessionPassCancelledOnItsOwnSession(t *testing.T) {
	for _, tc := range []struct {
		name string
		// run is the pass; cancel ends its context.
		run           func(t *testing.T, db *gorm.DB, cancel context.CancelFunc) error
		wantCancelled bool
		wantFailed    float64 // cleanup failures counted for reason "error"
	}{
		{"cancelled between two queries", func(t *testing.T, db *gorm.DB, cancel context.CancelFunc) error {
			var n int
			require.NoError(t, db.Raw("SELECT 1").Scan(&n).Error)
			cancel()
			return db.Raw("SELECT 2").Scan(&n).Error
		}, true, 0},
		{"cancelled during a query", func(t *testing.T, db *gorm.DB, cancel context.CancelFunc) error {
			var n int
			return db.Raw("SELECT 3").Scan(&n).Error
		}, true, 0},
		{"connection lost with the context live", func(t *testing.T, db *gorm.DB, cancel context.CancelFunc) error {
			var n int
			return db.Raw("SELECT 4").Scan(&n).Error
		}, false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			d := &advisoryTestDriver{}
			d.query = func(qctx context.Context, query string) (driver.Rows, error) {
				switch query {
				case "SELECT pg_try_advisory_lock($1), current_setting('statement_timeout')":
					return &advisoryTestRows{columns: []string{"locked", "timeout"}, values: [][]driver.Value{{true, "30s"}}}, nil
				case "SELECT pg_advisory_unlock($1), current_setting('statement_timeout')":
					return &advisoryTestRows{columns: []string{"released", "timeout"}, values: [][]driver.Value{{true, "30s"}}}, nil
				case "SELECT 1":
					return &advisoryTestRows{columns: []string{"n"}, values: [][]driver.Value{{int64(1)}}}, nil
				case "SELECT 2", "SELECT 4":
					// pgx: a statement refused because the context is done is safe to retry.
					return nil, driver.ErrBadConn
				case "SELECT 3":
					cancel()
					return nil, qctx.Err()
				}
				t.Errorf("unexpected query: %s", query)
				return nil, driver.ErrBadConn
			}
			pool := sql.OpenDB(d)
			defer pool.Close()
			db, err := gorm.Open(postgres.New(postgres.Config{Conn: pool}), &gorm.Config{DisableAutomaticPing: true})
			require.NoError(t, err)
			failed := func() float64 {
				return testutil.ToFloat64(advisorySessionCleanupFailures.WithLabelValues(advisoryCleanupError))
			}
			was := failed()
			ran, err := (&RdbManager{Database: db}).TryAdvisoryLockSession(ctx, 123, func(pinned *gorm.DB) error {
				return tc.run(t, pinned, cancel)
			})
			require.True(t, ran)
			require.Error(t, err)
			require.Equal(t, tc.wantCancelled, errors.Is(err, context.Canceled), "%v", err)
			if tc.name != "cancelled during a query" {
				require.ErrorIs(t, err, driver.ErrBadConn, "the driver's own error must stay in the chain")
			}
			require.Equal(t, tc.wantFailed, failed()-was, "cleanup failures counted for a pass that ended this way")
		})
	}
}
