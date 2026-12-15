// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package usageinventory

import (
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/usagefeed"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func usageInventoryDB(t *testing.T) (*gorm.DB, sqlmock.Sqlmock) {
	t.Helper()
	sqldb, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqldb.Close() })
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqldb}), &gorm.Config{DisableAutomaticPing: true})
	require.NoError(t, err)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	return db, mock
}

func TestUsageInventorySealsOnlyAcrossTheCutoff(t *testing.T) {
	cutoff := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name string
		late bool
	}{
		{name: "day end"},
		{name: "missed cutoff", late: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock := usageInventoryDB(t)
			mock.ExpectBegin()
			mock.ExpectQuery(`SELECT pg_try_advisory_xact_lock`).WillReturnRows(sqlmock.NewRows([]string{"locked"}).AddRow(true))
			mock.ExpectExec(`SET LOCAL lock_timeout`).WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectExec(`SET LOCAL statement_timeout = '5s'`).WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectExec(`SET LOCAL idle_in_transaction_session_timeout = '1s'`).WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectExec(`SELECT set_config`).WithArgs(cutoff.Format(time.RFC3339)).WillReturnResult(sqlmock.NewResult(0, 1))
			// The server must run the entire fence in one statement, even if the
			// client stops responding immediately after it sends the lock request.
			block := mock.ExpectExec(`DO .*LOCK TABLE "device-management"\.devices IN SHARE MODE;.*clock_timestamp\(\) >= cutoff.*interval '3 seconds'.*pg_sleep_until\(cutoff\).*clock_timestamp\(\) < cutoff.*INSERT INTO "device-management"\.usage_inventory_seals .*ON CONFLICT DO NOTHING;.*IF FOUND THEN.*INSERT INTO "device-management"\.tenant_usage_inventory .*count\(\*\).*WHERE d.deleted_at IS NULL AND NOT EXISTS .*p.completed_at IS NULL.*GROUP BY d.tenant_id`)
			if tc.late {
				block.WillReturnError(&pgconn.PgError{Code: "DC001"})
				mock.ExpectRollback()
			} else {
				block.WillReturnResult(sqlmock.NewResult(0, 0))
				mock.ExpectCommit()
			}
			mgr := &rdb.RdbManager{Database: db}
			err := SealUsageInventory(t.Context(), mgr, cutoff.Add(-time.Second))
			if !tc.late {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, core.ErrPassSkipped)
			}
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestUsageInventoryDistinguishesSilentFromUnsealed(t *testing.T) {
	db, mock := usageInventoryDB(t)
	first := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	last := first.AddDate(0, 0, 2)
	mock.ExpectBegin()
	mock.ExpectQuery(`FROM "purged_tenants".*token = \$1`).WithArgs("acme", 1).
		WillReturnRows(sqlmock.NewRows([]string{"token", "epoch", "completed_at"}))
	mock.ExpectQuery(`FROM "usage_inventory_seals".*day BETWEEN`).WithArgs("2026-11-01", "2026-11-03").
		WillReturnRows(sqlmock.NewRows([]string{"day"}).AddRow(first).AddRow(last))
	mock.ExpectQuery(`FROM "tenant_usage_inventory".*"tenant_id" = \$3`).WithArgs("2026-11-01", "2026-11-03", "acme").
		WillReturnRows(sqlmock.NewRows([]string{"tenant_id", "day", "count"}).AddRow("acme", last, 8))
	mock.ExpectCommit()
	got, err := ReadUsageInventory(t.Context(), &rdb.RdbManager{Database: db}, "acme", first, last)
	require.NoError(t, err)
	zero, eight := int64(0), int64(8)
	require.Equal(t, []usagefeed.Day{{Day: "2026-11-01", Count: &zero}, {Day: "2026-11-03", Count: &eight}}, got.Days)
	require.NoError(t, mock.ExpectationsWereMet())
}

// A token reused the day its purge completed: the day-end balance that day is the
// successor's (the predecessor's devices were erased before completion), so it is served.
// The day before it is not.
func TestUsageInventoryServesTheCompletionDayAfterTokenReuse(t *testing.T) {
	db, mock := usageInventoryDB(t)
	from := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	completed := time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC)
	epoch := completed.Add(-time.Hour)
	reused := time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)
	to := reused.AddDate(0, 0, 1)
	mock.ExpectBegin()
	mock.ExpectQuery(`FROM "purged_tenants".*token = \$1`).WithArgs("acme", 1).
		WillReturnRows(sqlmock.NewRows([]string{"token", "epoch", "completed_at"}).AddRow("acme", epoch, completed))
	mock.ExpectQuery(`FROM "usage_inventory_seals".*day BETWEEN`).WithArgs("2026-11-02", "2026-11-03").
		WillReturnRows(sqlmock.NewRows([]string{"day"}).AddRow(reused).AddRow(to))
	mock.ExpectQuery(`FROM "tenant_usage_inventory".*"tenant_id" = \$3`).WithArgs("2026-11-02", "2026-11-03", "acme").
		WillReturnRows(sqlmock.NewRows([]string{"tenant_id", "day", "count"}).AddRow("acme", reused, 3))
	mock.ExpectCommit()
	got, err := ReadUsageInventory(t.Context(), &rdb.RdbManager{Database: db}, "acme", from, to)
	require.NoError(t, err)
	three, zero := int64(3), int64(0)
	require.Equal(t, []usagefeed.Day{{Day: "2026-11-02", Count: &three}, {Day: "2026-11-03", Count: &zero}}, got.Days)
	require.Equal(t, epoch, *got.Epoch)
	require.NoError(t, mock.ExpectationsWereMet())
	require.NoError(t, got.Validate("acme", usagefeed.Balance, from, to))
}
