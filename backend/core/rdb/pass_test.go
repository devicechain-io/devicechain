// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestSingletonResult(t *testing.T) {
	failure := errors.New("failure")
	partial := fmt.Errorf("some work: %w", core.ErrPassPartial)
	for _, tc := range []struct {
		name      string
		ran       bool
		err, want error
		text      string
	}{
		{"skip", false, nil, core.ErrPassSkipped, "pass skipped"},
		{"acquire failure", false, failure, failure, "acquiring the example lock: failure"},
		{"success", true, nil, nil, ""},
		{"callback failure", true, failure, failure, "failure"},
		{"partial", true, partial, partial, partial.Error()},
		{"callback skip", true, core.ErrPassSkipped, core.ErrPassSkipped, "pass skipped"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := SingletonResult(tc.ran, tc.err, "example")
			if !errors.Is(got, tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
			if got != nil && got.Error() != tc.text {
				t.Fatalf("got %q, want %q", got, tc.text)
			}
			if tc.ran && got != tc.err {
				t.Fatalf("callback error identity lost: %v", got)
			}
		})
	}
}

func TestAdvisorySessionPoolReuseRequiresConfirmedCleanup(t *testing.T) {
	timeout := &pgconn.PgError{Code: "57014", Message: "canceling statement due to statement timeout"}
	for _, tc := range []struct {
		name       string
		acquireErr error
		cleanupErr error
		released   bool
		timeout    string
		wantClosed bool
		wantFailed string // the cleanup-failure reason counted, if any
	}{
		{name: "unchanged and unlocked", released: true, timeout: "30s"},
		{name: "changed and unlocked", released: true, timeout: "3min", wantClosed: true},
		{name: "unlock not confirmed", timeout: "30s", wantClosed: true, wantFailed: advisoryCleanupNotHeld},
		{name: "cleanup timed out", cleanupErr: timeout, wantClosed: true, wantFailed: advisoryCleanupError},
		{name: "acquire timed out", acquireErr: timeout, wantClosed: true},
	} {
		for _, callbackErr := range []error{nil, errors.New("callback failed")} {
			t.Run(fmt.Sprintf("%s/callback error %v", tc.name, callbackErr != nil), func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				d := &advisoryTestDriver{query: func(ctx context.Context, query string) (driver.Rows, error) {
					switch query {
					case "SELECT pg_try_advisory_lock($1), current_setting('statement_timeout')":
						if tc.acquireErr != nil {
							return nil, tc.acquireErr
						}
						return &advisoryTestRows{columns: []string{"locked", "timeout"}, values: [][]driver.Value{{true, "30s"}}}, nil
					case "SELECT pg_advisory_unlock($1), current_setting('statement_timeout')":
						require.NoError(t, ctx.Err(), "cleanup must run after caller cancellation")
						if tc.cleanupErr != nil {
							return nil, tc.cleanupErr
						}
						return &advisoryTestRows{columns: []string{"released", "timeout"}, values: [][]driver.Value{{tc.released, tc.timeout}}}, nil
					default:
						t.Errorf("unexpected query: %s", query)
						return nil, errors.New("unexpected query")
					}
				}}
				pool := sql.OpenDB(d)
				defer pool.Close()
				db, err := gorm.Open(postgres.New(postgres.Config{Conn: pool}), &gorm.Config{DisableAutomaticPing: true})
				require.NoError(t, err)
				before := map[string]float64{}
				for _, reason := range []string{advisoryCleanupError, advisoryCleanupNotHeld} {
					before[reason] = testutil.ToFloat64(advisorySessionCleanupFailures.WithLabelValues(reason))
				}
				ran, err := (&RdbManager{Database: db}).TryAdvisoryLockSession(ctx, 123, func(*gorm.DB) error {
					require.NoError(t, tc.acquireErr, "callback ran after an unconfirmed acquire")
					cancel()
					return callbackErr
				})
				switch {
				case tc.acquireErr != nil:
					require.False(t, ran)
					require.ErrorIs(t, err, tc.acquireErr)
				case callbackErr != nil:
					require.True(t, ran)
					require.ErrorIs(t, err, callbackErr)
				default:
					require.True(t, ran)
					require.NoError(t, err, "a cleanup failure must not change what the callback returned")
				}
				require.Equal(t, tc.wantClosed, d.closed, "pool reused a session without confirmed cleanup or discarded a clean one")
				for reason, was := range before {
					want := 0.0
					if reason == tc.wantFailed {
						want = 1
					}
					require.Equal(t, want, testutil.ToFloat64(advisorySessionCleanupFailures.WithLabelValues(reason))-was,
						"cleanup failures counted for reason %q", reason)
				}
			})
		}
	}
}
