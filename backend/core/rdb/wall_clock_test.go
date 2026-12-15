// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package rdb

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestWallClockPostgres(t *testing.T) {
	want := time.Date(2026, 12, 14, 9, 0, 0, 123456000, time.FixedZone("fixture", -5*3600))
	var queries []string
	conn := sql.OpenDB(&advisoryTestDriver{query: func(_ context.Context, query string) (driver.Rows, error) {
		queries = append(queries, query)
		return &advisoryTestRows{columns: []string{"clock_timestamp"}, values: [][]driver.Value{{want}}}, nil
	}})
	t.Cleanup(func() { conn.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: conn}))
	require.NoError(t, err)
	fallback := func() time.Time {
		t.Fatal("PostgreSQL must never use the fallback")
		return time.Time{}
	}

	require.Equal(t, gorm.Expr("clock_timestamp()"), WallNowExpr(db, fallback))
	require.Empty(t, queries)
	got, err := WallNow(db, fallback)
	require.NoError(t, err)
	require.Equal(t, want, got)
	require.Equal(t, []string{"SELECT clock_timestamp()"}, queries)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = WallNow(db.WithContext(ctx), fallback)
	require.ErrorIs(t, err, context.Canceled)
}

func TestWallClockSQLite(t *testing.T) {
	db := newTestDB(t)
	want := time.Date(2026, 12, 14, 9, 0, 0, 123456789, time.FixedZone("fixture", -5*3600))
	calls := 0
	fallback := func() time.Time {
		calls++
		return want
	}
	got, err := WallNow(db, fallback)
	require.NoError(t, err)
	require.Equal(t, want, got)
	require.Equal(t, 1, calls)
	require.Equal(t, want, WallNowExpr(db, fallback))
	require.Equal(t, 2, calls)
}
