// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package backfill

import (
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"regexp"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/devicechain-io/dc-event-management/model"
)

func TestRollupTimeoutStopsOnCallerCancellation(t *testing.T) {
	db, mock := hourlyMockDB(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	require.NoError(t, db.Callback().Raw().After("gorm:raw").Register("cancel-caller", func(*gorm.DB) {
		cancel()
	}))
	mock.ExpectExec(`^SET statement_timeout = 60000$`).WillReturnError(&pgconn.PgError{
		Code: "57014", Message: "canceling statement due to statement timeout",
	})
	require.ErrorIs(t, setStatementTimeout(db.WithContext(ctx), time.Minute, time.Time{}), context.Canceled)
}

func TestRollupTimeoutRetryHasSetupDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		db, mock := hourlyMockDB(t)
		oldTimer := &pgconn.PgError{Code: "57014", Message: "canceling statement due to statement timeout"}
		for range 2 {
			mock.ExpectExec(`^SET statement_timeout = 0$`).WillDelayFor(600 * time.Millisecond).WillReturnError(oldTimer)
		}
		start := time.Now()
		require.Error(t, setStatementTimeout(db.WithContext(t.Context()), 0, time.Time{}))
		require.Equal(t, time.Second, time.Since(start))
	})
}

func TestRefreshRollupsPreservesFinalMillisecond(t *testing.T) {
	for _, tc := range []struct {
		name                   string
		minuteDelay, setterLag time.Duration
		setterSucceeds         bool
	}{
		{"positive", time.Second - 500*time.Microsecond, 0, false},
		{"spent", time.Second, 0, false},
		{"spent-during-retry", time.Second - 500*time.Microsecond, 500 * time.Microsecond, false},
		{"spent-during-set", time.Second - 500*time.Microsecond, 500 * time.Microsecond, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				db, mock := hourlyMockDB(t)
				end := time.Now().Truncate(time.Hour)
				start := end.Add(-time.Hour)
				mock.ExpectExec(`^SET statement_timeout = 1000$`).WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectExec(`CALL refresh_continuous_aggregate`).WithArgs(rollupView, start, end).
					WillDelayFor(tc.minuteDelay).WillReturnResult(sqlmock.NewResult(0, 1))
				if tc.minuteDelay < time.Second {
					set := mock.ExpectExec(`^SET statement_timeout = 1$`).WillDelayFor(tc.setterLag)
					if tc.setterSucceeds {
						set.WillReturnResult(sqlmock.NewResult(0, 1))
					} else {
						set.WillReturnError(&pgconn.PgError{Code: "57014", Message: "canceling statement due to statement timeout"})
					}
				}
				if tc.name == "positive" {
					mock.ExpectExec(`^SET statement_timeout = 1$`).WillReturnResult(sqlmock.NewResult(0, 1))
					mock.ExpectExec(`CALL refresh_continuous_aggregate`).WithArgs(rollupViewHourly, start, end).
						WillReturnResult(sqlmock.NewResult(0, 1))
				}
				err := refreshRollups(db, start, end, time.Second)
				if tc.name != "positive" {
					var pgErr *pgconn.PgError
					require.ErrorAs(t, err, &pgErr)
					require.Equal(t, "57014", pgErr.Code)
					require.Equal(t, "the window's refresh budget was spent on the minute aggregate", pgErr.Message)
				} else {
					require.NoError(t, err)
				}
			})
		})
	}
}

func TestCalculatedRefreshWaitsForTimeoutRestoreBeforeProgress(t *testing.T) {
	for _, retryable := range []bool{true, false} {
		name := "old-timer"
		if !retryable {
			name = "restore-fails"
		}
		t.Run(name, func(t *testing.T) {
			db, mock := hourlyMockDB(t)
			now := time.Now().UTC().Truncate(time.Hour)
			start := now.Add(-60 * 24 * time.Hour)
			end := start.Add(24 * time.Hour)
			job := &model.CalculatedBackfill{RangeFrom: start, RangeTo: end, Written: 1, Phase: model.BackfillPhaseRefresh}
			ms := &core.Microservice{FunctionalArea: "event-management"}
			ms.UseMetricsRegistry(prometheus.NewRegistry())
			w := &Worker{now: func() time.Time { return now }, metrics: NewMetrics(ms), failures: make(map[string]int)}
			w.hooks.refresh = func(context.Context, *gorm.DB, time.Time, time.Time) error { return nil }
			r := &jobRun{db: db, w: w, job: job}
			mock.ExpectQuery(`timescaledb_information.chunks`).WillReturnRows(sqlmock.NewRows(
				[]string{"range_start", "range_end", "is_compressed"}).AddRow(start, end, false))
			mock.ExpectExec(`^SET statement_timeout = 1800000$`).WillReturnResult(sqlmock.NewResult(0, 1))
			restoreErr := errors.New("restore failed")
			if retryable {
				restoreErr = &pgconn.PgError{Code: "57014", Message: "canceling statement due to statement timeout"}
			}
			mock.ExpectExec(`^SET statement_timeout = 60000$`).WillReturnError(restoreErr)
			if retryable {
				mock.ExpectExec(`^SET statement_timeout = 60000$`).WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectBegin()
				mock.ExpectExec(`UPDATE .*calculated_backfills`).WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectCommit()
			}
			if retryable {
				_, err := r.refreshNext(t.Context())
				require.NoError(t, err)
				require.Equal(t, &end, r.job.RefreshCursor)
			} else {
				err := w.work(t.Context(), r)
				require.ErrorIs(t, err, restoreErr)
				require.Nil(t, r.job.RefreshCursor)
				require.Empty(t, w.failures, "the worker must stop before handling a job failure on this session")
			}
		})
	}
}

func TestRollupTimeoutChangesUseSharedSetter(t *testing.T) {
	files, err := os.ReadDir(".")
	require.NoError(t, err)
	positions := token.NewFileSet()
	setter := regexp.MustCompile(`(?i)\b(set\s+(?:(?:local|session)\s+)?|reset\s+|set_config\s*\(\s*')["']?statement_timeout\b`)
	for _, entry := range files {
		name := entry.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") || name == "statement_timeout.go" {
			continue
		}
		file, err := parser.ParseFile(positions, name, nil, 0)
		require.NoError(t, err)
		ast.Inspect(file, func(node ast.Node) bool {
			if lit, ok := node.(*ast.BasicLit); ok && lit.Kind == token.STRING && setter.MatchString(lit.Value) {
				t.Errorf("%s changes statement_timeout directly", positions.Position(lit.Pos()))
			}
			return true
		})
	}
}
