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
		name                string
		before, after, seal bool
	}{
		{name: "day end", before: true, after: true, seal: true},
		{name: "another replica sealed", before: true, after: true},
		{name: "lock acquired too late"},
		{name: "clock has not reached cutoff", before: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, mock := usageInventoryDB(t)
			mock.ExpectBegin()
			mock.ExpectQuery(`SELECT pg_try_advisory_xact_lock`).WillReturnRows(sqlmock.NewRows([]string{"locked"}).AddRow(true))
			mock.ExpectExec(`SET LOCAL lock_timeout`).WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectExec(`SET LOCAL statement_timeout`).WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectExec(`LOCK TABLE "device-management"\.devices IN SHARE MODE`).WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectQuery(`SELECT clock_timestamp\(\) < .*AND clock_timestamp`).WithArgs(cutoff, cutoff).
				WillReturnRows(sqlmock.NewRows([]string{"before"}).AddRow(tc.before))
			if tc.before {
				mock.ExpectExec(`SELECT pg_sleep_until`).WithArgs(cutoff).WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectQuery(`SELECT clock_timestamp\(\) >=`).WithArgs(cutoff).
					WillReturnRows(sqlmock.NewRows([]string{"after"}).AddRow(tc.after))
				if tc.after {
					var affected int64
					if tc.seal {
						affected = 1
					}
					mock.ExpectExec(`INSERT INTO "device-management"\.usage_inventory_seals .*ON CONFLICT DO NOTHING`).
						WithArgs("2026-11-01").WillReturnResult(sqlmock.NewResult(0, affected))
					if tc.seal {
						mock.ExpectExec(`INSERT INTO "device-management"\.tenant_usage_inventory .*count\(\*\).*WHERE d.deleted_at IS NULL AND NOT EXISTS .*p.completed_at IS NULL.*GROUP BY d.tenant_id`).
							WithArgs("2026-11-01").WillReturnResult(sqlmock.NewResult(0, 2))
					}
				}
			}
			if tc.after {
				mock.ExpectCommit()
			} else {
				mock.ExpectRollback()
			}
			mgr := &rdb.RdbManager{Database: db}
			err := SealUsageInventory(t.Context(), mgr, cutoff.Add(-time.Second))
			if tc.after {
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
