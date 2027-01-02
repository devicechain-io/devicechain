// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package main

import (
	"net"
	"net/url"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

// integrationTx is rolled back, and its connection closed, when the test ends.
func integrationTx(t *testing.T) *gorm.DB {
	t.Helper()
	env := func(key, fallback string) string {
		if v := os.Getenv(key); v != "" {
			return v
		}
		return fallback
	}
	dsn := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(env("DC_IT_PGUSER", "postgres"), env("DC_IT_PGPASSWORD", "postgres")),
		Host:     net.JoinHostPort(env("DC_IT_PGHOST", "127.0.0.1"), env("DC_IT_PGPORT", "5432")),
		Path:     "/postgres",
		RawQuery: "sslmode=disable",
	}
	db, err := gorm.Open(postgres.Open(dsn.String()), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })
	tx := db.Begin()
	require.NoError(t, tx.Error)
	t.Cleanup(func() { tx.Rollback() })
	return tx
}

func TestCommandUsageSweepAcrossMidnightPostgres(t *testing.T) {
	tx := integrationTx(t)
	exec := func(sql string) {
		t.Helper()
		require.NoError(t, tx.Exec(sql).Error)
	}
	exec(`SET LOCAL TIME ZONE 'America/New_York'`)
	exec(`CREATE SCHEMA "command-delivery"`)
	exec(`CREATE TABLE "command-delivery".commands (tenant_id varchar, created_at timestamptz)`)
	exec(`CREATE TABLE "command-delivery".usage_command_coverage (first_day date, sealed_through date)`)
	exec(`CREATE TABLE "command-delivery".tenant_usage_commands (tenant_id varchar, day date)`)
	exec(`CREATE TABLE "command-delivery".tenant_usage_command_stripes (tenant_id varchar, day date)`)
	exec(`INSERT INTO "command-delivery".usage_command_coverage VALUES ('2026-11-02', NULL)`)
	exec(`INSERT INTO "command-delivery".commands VALUES ('acme', '2026-11-02 23:59:59+00'), ('other', '2026-11-03 00:00:00+00')`)
	check := func(totals, stripes bool) {
		t.Helper()
		for table, want := range map[string]bool{"tenant_usage_commands": totals, "tenant_usage_command_stripes": stripes} {
			got, _, err := tableSweepExemptUnless["command-delivery."+table](t.Context(), tx, "acme")
			require.NoError(t, err)
			require.Equal(t, want, got, table)
		}
	}
	check(false, true)
	exec(`UPDATE "command-delivery".usage_command_coverage SET sealed_through = '2026-11-02'`)
	check(true, false)
	exec(`INSERT INTO "command-delivery".tenant_usage_commands VALUES ('acme', '2026-11-02')`)
	check(true, false)
	exec(`INSERT INTO "command-delivery".commands VALUES ('acme', '2026-11-03 00:00:00+00')`)
	check(true, true)
	// The installation day (the day before first_day) is counted by the trigger from the
	// migration on, so a broken trigger there must still be seen: admissions on that day,
	// nothing in either table, and first_day tomorrow.
	exec(`DELETE FROM "command-delivery".commands`)
	exec(`DELETE FROM "command-delivery".tenant_usage_commands`)
	exec(`UPDATE "command-delivery".usage_command_coverage SET sealed_through = NULL`)
	exec(`INSERT INTO "command-delivery".commands VALUES ('acme', '2026-11-01 12:00:00+00')`)
	check(false, true)
}
