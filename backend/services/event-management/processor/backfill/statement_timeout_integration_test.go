// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package backfill

import (
	"context"
	"net"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestIntegrationTailReplacesTimeoutAfterPostgresCancelsSetter(t *testing.T) {
	dsn := url.URL{
		Scheme: "postgres", Path: "/postgres", RawQuery: "sslmode=disable&connect_timeout=5",
		Host: net.JoinHostPort(envOr("DC_IT_PGHOST", "localhost"), envOr("DC_IT_PGPORT", "5432")),
		User: url.UserPassword(envOr("DC_IT_PGUSER", "postgres"), envOr("DC_IT_PGPASSWORD", "devicechain")),
	}
	db, err := gorm.Open(postgres.Open(dsn.String()), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	ms := &core.Microservice{FunctionalArea: "event-management"}
	ms.UseMetricsRegistry(prometheus.NewRegistry())
	s := &TailSweeper{now: time.Now, metrics: NewMetrics(ms)}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	require.NoError(t, db.WithContext(ctx).Connection(func(session *gorm.DB) error {
		require.NoError(t, session.Exec(`SET statement_timeout = '30ms'`).Error)
		attempts, refreshed := 0, 0
		var firstErr error
		require.NoError(t, db.Callback().Raw().Before("gorm:raw").Register("slow-first-setter", func(tx *gorm.DB) {
			sql := tx.Statement.SQL.String()
			if !strings.HasPrefix(sql, "SET statement_timeout") && !strings.HasPrefix(sql, "SELECT set_config") {
				return
			}
			attempts++
			if attempts == 1 {
				// Force the timing using a real server-side wait in the setter.
				tx.Statement.SQL.Reset()
				tx.Statement.Vars = nil
				tx.Statement.SQL.WriteString(`SELECT set_config('statement_timeout', '3min', false) FROM pg_sleep(0.2)`)
			}
		}))
		require.NoError(t, db.Callback().Raw().After("gorm:raw").Register("record-first-setter", func(tx *gorm.DB) {
			if attempts == 1 {
				firstErr = tx.Error
			}
		}))
		s.refresh = func(_ context.Context, db *gorm.DB, _, _ time.Time) error {
			refreshed++
			var timeoutMillis int
			require.NoError(t, db.Raw(`SELECT setting::int FROM pg_settings WHERE name = 'statement_timeout'`).Row().Scan(&timeoutMillis))
			require.EqualValues(t, tailWindowTimeout.Milliseconds(), timeoutMillis)
			return nil
		}
		err := s.refreshWindow(ctx, session, chunkWindow{})
		var pgErr *pgconn.PgError
		require.ErrorAs(t, firstErr, &pgErr)
		require.Equal(t, "57014", pgErr.Code)
		require.Equal(t, "canceling statement due to statement timeout", pgErr.Message)
		require.NoError(t, err)
		require.Equal(t, 2, attempts)
		require.Equal(t, 1, refreshed)
		return nil
	}))
}
