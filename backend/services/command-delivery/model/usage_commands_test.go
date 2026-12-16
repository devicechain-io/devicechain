// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/usagefeed"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func commandUsageDB(t *testing.T) (*gorm.DB, sqlmock.Sqlmock) {
	t.Helper()
	sqldb, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqldb.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqldb}), &gorm.Config{DisableAutomaticPing: true})
	require.NoError(t, err)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	return db, mock
}

func TestCommandUsageCaptureInstallsWithCoverageInOneTransaction(t *testing.T) {
	db, mock := commandUsageDB(t)
	// A busy old writer must make the DDL give up its place in the queue.
	mock.ExpectBegin()
	expectUsageTimeouts(mock)
	mock.ExpectExec(`SAVEPOINT`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`CREATE TABLE`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`CREATE TABLE`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`CREATE OR REPLACE FUNCTION`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`CREATE OR REPLACE TRIGGER`).WillReturnError(&pgconn.PgError{Code: "55P03"})
	mock.ExpectExec(`ROLLBACK TO SAVEPOINT`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectRollback()
	mock.ExpectBegin()
	expectUsageTimeouts(mock)
	mock.ExpectExec(`SAVEPOINT`).WillReturnResult(sqlmock.NewResult(0, 0))
	for _, pattern := range []string{
		`CREATE TABLE IF NOT EXISTS "command-delivery"\.usage_command_coverage`,
		`CREATE TABLE IF NOT EXISTS "command-delivery"\.tenant_usage_commands.*PRIMARY KEY \(tenant_id, day\)`,
		`CREATE OR REPLACE FUNCTION .*admission_day date := \(clock_timestamp\(\) AT TIME ZONE 'UTC'\)::date;.*SELECT tenant_id, admission_day, count\(\*\) FROM usage_admitted_commands.*count = totals.count \+ EXCLUDED.count`,
		`CREATE OR REPLACE TRIGGER count_usage_commands AFTER INSERT ON "command-delivery"\.commands REFERENCING NEW TABLE AS usage_admitted_commands FOR EACH STATEMENT`,
		`INSERT INTO "command-delivery"\.usage_command_coverage .*AT TIME ZONE 'UTC'\)::date \+ 1\) ON CONFLICT DO NOTHING`,
	} {
		mock.ExpectExec(pattern).WillReturnResult(sqlmock.NewResult(0, 0))
	}
	mock.ExpectCommit()
	for _, m := range Migrations {
		if m.ID == "20270310120000" {
			require.NoError(t, m.Migrate(db))
		}
	}
	require.NoError(t, mock.ExpectationsWereMet())
}

func expectCommandElection(mock sqlmock.Sqlmock, won bool) {
	mock.ExpectQuery(`SELECT pg_try_advisory_xact_lock`).WillReturnRows(sqlmock.NewRows([]string{"won"}).AddRow(won))
}

func expectUsageTimeouts(mock sqlmock.Sqlmock) {
	mock.ExpectExec(`SET LOCAL lock_timeout = '250ms'`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`SET LOCAL statement_timeout = '1s'`).WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`SET LOCAL idle_in_transaction_session_timeout = '1s'`).WillReturnResult(sqlmock.NewResult(0, 0))
}

func expectCommandFence(mock sqlmock.Sqlmock) *sqlmock.ExpectedExec {
	expectUsageTimeouts(mock)
	return mock.ExpectExec(`DO .*IF NOT EXISTS .*drained_through IS NULL OR drained_through <= sealed_through.*THEN RETURN; END IF;.*LOCK TABLE "command-delivery"\.commands IN SHARE MODE;.*UPDATE "command-delivery"\.usage_command_coverage SET drained_through = \(clock_timestamp\(\) AT TIME ZONE 'UTC'\)::date - 1;`)
}

func expectCommandBatch(mock sqlmock.Sqlmock) *sqlmock.ExpectedExec {
	mock.ExpectBegin()
	expectCommandElection(mock, true)
	expectUsageTimeouts(mock)
	return mock.ExpectExec(`WITH batch AS .*WHERE day <= \(SELECT drained_through .*ORDER BY day LIMIT 512 FOR UPDATE.*DELETE FROM .*tenant_usage_command_stripes.*WHERE s.ctid = b.ctid RETURNING.*INSERT INTO .*tenant_usage_commands .*sum\(count\).*GROUP BY tenant_id, day.*count = totals.count \+ EXCLUDED.count`)
}

func TestCommandUsageCollectsIndependentWriterStripesAtSeal(t *testing.T) {
	db, mock := commandUsageDB(t)
	mock.ExpectBegin()
	expectUsageTimeouts(mock)
	mock.ExpectQuery(`information_schema.tables`).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	for _, pattern := range []string{
		`CREATE TABLE "tenant_usage_command_stripes".*"tenant_id" varchar\(128\).*PRIMARY KEY \("tenant_id","day","writer"\)`,
		`CREATE OR REPLACE FUNCTION .*count_usage_commands.*INSERT INTO .*tenant_usage_command_stripes.*pg_backend_pid\(\), count\(\*\).*ON CONFLICT \(tenant_id, day, writer\) DO UPDATE SET count = totals.count \+ EXCLUDED.count`,
		`CREATE OR REPLACE FUNCTION .*seal_usage_commands.*DELETE FROM .*tenant_usage_command_stripes WHERE day <= NEW.sealed_through RETURNING.*INSERT INTO .*tenant_usage_commands .*sum\(count\).*GROUP BY tenant_id, day.*count = totals.count \+ EXCLUDED.count`,
		`CREATE OR REPLACE TRIGGER seal_usage_commands BEFORE UPDATE OF sealed_through ON "command-delivery".usage_command_coverage`,
	} {
		mock.ExpectExec(pattern).WillReturnResult(sqlmock.NewResult(0, 0))
	}
	mock.ExpectCommit()
	for _, m := range Migrations {
		if m.ID == "20270311120000" {
			require.NoError(t, m.Migrate(db))
		}
	}
	require.NoError(t, mock.ExpectationsWereMet())
}

// expectCommandUsageRead is the lock-free read of sealed history that every request ends in.
func expectCommandUsageRead(mock sqlmock.Sqlmock, coverage time.Time, sealed any, from, to string, counts *sqlmock.Rows) {
	mock.ExpectBegin()
	mock.ExpectQuery(`FROM "purged_tenants".*token = \$1`).WithArgs("acme", 1).
		WillReturnRows(sqlmock.NewRows([]string{"token", "epoch", "completed_at"}))
	mock.ExpectQuery(`FROM "usage_command_coverage"`).WithArgs(1).
		WillReturnRows(sqlmock.NewRows([]string{"first_day", "sealed_through"}).AddRow(coverage, sealed))
	if counts != nil {
		mock.ExpectQuery(`FROM "tenant_usage_commands".*"tenant_id" = \$3`).WithArgs(from, to, "acme").WillReturnRows(counts)
	}
	mock.ExpectCommit()
}

func TestReadUsageCommandsDrainsWritersOnlyToAdvanceTheSeal(t *testing.T) {
	cutover := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
	sealed := cutover.AddDate(0, 0, 1)
	four, zero := int64(4), int64(0)
	want := []usagefeed.Day{{Day: "2026-11-02", Count: &four}, {Day: "2026-11-03", Count: &zero}}

	t.Run("first read after a cutoff drains writers, then advances", func(t *testing.T) {
		db, mock := commandUsageDB(t)
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT sealed_through IS NULL OR sealed_through < \(clock_timestamp\(\) AT TIME ZONE 'UTC'\)::date - 1`).
			WillReturnRows(sqlmock.NewRows([]string{"due"}).AddRow(true))
		expectCommandElection(mock, true)
		expectCommandFence(mock).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()
		expectCommandBatch(mock).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()
		expectCommandBatch(mock).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`UPDATE .*usage_command_coverage SET sealed_through = drained_through .*sealed_through IS NULL OR sealed_through < drained_through`).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()
		expectCommandUsageRead(mock, cutover, sealed, "2026-11-02", "2026-11-03",
			sqlmock.NewRows([]string{"tenant_id", "day", "count"}).AddRow("acme", cutover, 4))
		report, err := ReadUsageCommands(t.Context(), &rdb.RdbManager{Database: db}, "acme", cutover.AddDate(0, 0, -1), sealed.AddDate(0, 0, 5))
		require.NoError(t, err)
		require.Equal(t, want, report.Days)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("interrupted catch-up commits a batch and reserves history time", func(t *testing.T) {
		db, mock := commandUsageDB(t)
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		deadline, _ := ctx.Deadline()
		require.NoError(t, db.Callback().Raw().Before("gorm:raw").Register("test:seal-budget", func(tx *gorm.DB) {
			end, ok := tx.Statement.Context.Deadline()
			require.True(t, ok)
			require.Greater(t, deadline.Sub(end), time.Second)
		}))
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT sealed_through IS NULL`).WillReturnRows(sqlmock.NewRows([]string{"due"}).AddRow(true))
		expectCommandElection(mock, true)
		expectCommandFence(mock).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectCommit()
		expectCommandBatch(mock).WillReturnResult(sqlmock.NewResult(0, 3))
		mock.ExpectCommit()
		expectCommandBatch(mock).WillReturnError(context.DeadlineExceeded)
		mock.ExpectRollback()
		expectCommandUsageRead(mock, cutover, sealed, "2026-11-02", "2026-11-03",
			sqlmock.NewRows([]string{"tenant_id", "day", "count"}).AddRow("acme", cutover, 4))
		report, err := ReadUsageCommands(ctx, &rdb.RdbManager{Database: db}, "acme", cutover, sealed.AddDate(0, 0, 1))
		require.NoError(t, err)
		require.Equal(t, want, report.Days)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("another reader is sealing so serve history immediately", func(t *testing.T) {
		db, mock := commandUsageDB(t)
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT sealed_through IS NULL`).WillReturnRows(sqlmock.NewRows([]string{"due"}).AddRow(true))
		expectCommandElection(mock, false)
		mock.ExpectCommit()
		expectCommandUsageRead(mock, cutover, sealed, "2026-11-02", "2026-11-03",
			sqlmock.NewRows([]string{"tenant_id", "day", "count"}).AddRow("acme", cutover, 4))
		report, err := ReadUsageCommands(t.Context(), &rdb.RdbManager{Database: db}, "acme", cutover, sealed)
		require.NoError(t, err)
		require.Equal(t, want, report.Days)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("sealed history is read without the lock", func(t *testing.T) {
		db, mock := commandUsageDB(t)
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT sealed_through IS NULL`).WillReturnRows(sqlmock.NewRows([]string{"due"}).AddRow(false))
		mock.ExpectCommit()
		expectCommandUsageRead(mock, cutover, sealed, "2026-11-02", "2026-11-03",
			sqlmock.NewRows([]string{"tenant_id", "day", "count"}).AddRow("acme", cutover, 4))
		report, err := ReadUsageCommands(t.Context(), &rdb.RdbManager{Database: db}, "acme", cutover, sealed.AddDate(0, 0, 5))
		require.NoError(t, err)
		require.Equal(t, want, report.Days)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("a seal that cannot take the lock serves what is already sealed", func(t *testing.T) {
		db, mock := commandUsageDB(t)
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT sealed_through IS NULL`).WillReturnRows(sqlmock.NewRows([]string{"due"}).AddRow(true))
		expectCommandElection(mock, true)
		expectCommandFence(mock).WillReturnError(errors.New("canceling statement due to lock timeout"))
		mock.ExpectRollback()
		expectCommandUsageRead(mock, cutover, sealed, "2026-11-02", "2026-11-03",
			sqlmock.NewRows([]string{"tenant_id", "day", "count"}).AddRow("acme", cutover, 4))
		report, err := ReadUsageCommands(t.Context(), &rdb.RdbManager{Database: db}, "acme", cutover, sealed.AddDate(0, 0, 5))
		require.NoError(t, err)
		require.Equal(t, want, report.Days)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("nothing is served before the first seal", func(t *testing.T) {
		db, mock := commandUsageDB(t)
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT sealed_through IS NULL`).WillReturnRows(sqlmock.NewRows([]string{"due"}).AddRow(true))
		expectCommandElection(mock, true)
		expectCommandFence(mock).WillReturnError(errors.New("canceling statement due to lock timeout"))
		mock.ExpectRollback()
		expectCommandUsageRead(mock, cutover, nil, "", "", nil)
		report, err := ReadUsageCommands(t.Context(), &rdb.RdbManager{Database: db}, "acme", cutover, sealed)
		require.NoError(t, err)
		require.Empty(t, report.Days)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestReadUsageCommandsExcludesPreviousIncarnation(t *testing.T) {
	db, mock := commandUsageDB(t)
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	epoch := start.Add(time.Hour)
	completed := start.Add(36 * time.Hour)
	last := start.AddDate(0, 0, 2)
	mock.ExpectBegin()
	mock.ExpectQuery(`SELECT sealed_through IS NULL`).WillReturnRows(sqlmock.NewRows([]string{"due"}).AddRow(false))
	mock.ExpectCommit()
	mock.ExpectBegin()
	mock.ExpectQuery(`FROM "purged_tenants"`).WithArgs("acme", 1).
		WillReturnRows(sqlmock.NewRows([]string{"token", "epoch", "completed_at"}).AddRow("acme", epoch, completed))
	mock.ExpectQuery(`FROM "usage_command_coverage"`).
		WillReturnRows(sqlmock.NewRows([]string{"first_day", "sealed_through"}).AddRow(start, last))
	mock.ExpectQuery(`FROM "tenant_usage_commands"`).WithArgs("2026-11-03", "2026-11-03", "acme").
		WillReturnRows(sqlmock.NewRows([]string{"tenant_id", "day", "count"}).AddRow("acme", last, 7))
	mock.ExpectCommit()
	report, err := ReadUsageCommands(t.Context(), &rdb.RdbManager{Database: db}, "acme", start, last)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
	require.Equal(t, &epoch, report.Epoch)
	seven := int64(7)
	require.Equal(t, []usagefeed.Day{{Day: "2026-11-03", Count: &seven}}, report.Days)
}

// A flow shares the day its predecessor's purge completed, so that day is never served.
func TestUsageCommandBoundsStartAfterTheCompletionDay(t *testing.T) {
	coverage := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	completed := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	first, last := usageCommandBounds(coverage, coverage.AddDate(0, 0, 9), &completed, coverage, coverage.AddDate(0, 0, 5))
	require.Equal(t, time.Date(2026, 11, 4, 0, 0, 0, 0, time.UTC), first)
	require.Equal(t, coverage.AddDate(0, 0, 5), last)
}
