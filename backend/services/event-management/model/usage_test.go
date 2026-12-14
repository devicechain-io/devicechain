// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func utc(y int, m time.Month, d, h int) time.Time { return time.Date(y, m, d, h, 0, 0, 0, time.UTC) }

func TestValidateUsageRange(t *testing.T) {
	assert.NoError(t, ValidateUsageRange(utc(2026, 11, 1, 0), utc(2026, 11, 1, 23)), "one day is a range")
	assert.NoError(t, ValidateUsageRange(utc(2026, 1, 1, 0), utc(2027, 1, 1, 0)), "366 days is the bound")
	assert.ErrorIs(t, ValidateUsageRange(utc(2026, 11, 2, 0), utc(2026, 11, 1, 0)), ErrUsageRange)
	assert.ErrorIs(t, ValidateUsageRange(utc(2026, 1, 1, 0), utc(2027, 1, 2, 0)), ErrUsageRange, "367 days")
}

// A day with no record reads zero and is present, never absent: the contract a bill is built on.
// Completeness comes from the ledger alone, so a day with no row is complete only once all its
// hours were measured.
func TestFillUsageDaysZeroFillsEveryDay(t *testing.T) {
	f, e := utc(2026, 11, 1, 0), utc(2026, 11, 3, 0)
	rows := []tenantUsageRow{{Day: utc(2026, 11, 2, 0), EventsIngested: 7, DevicesActive: 3, DevicesPeak: 2, DeviceHours: 48,
		RolledUpAt: utc(2026, 11, 3, 1)}}
	ledger := map[string]int64{"2026-11-01": usageFullDay, "2026-11-02": usageFullDay, "2026-11-03": 1<<5 - 1}

	got := fillUsageDays("acme", f, e, rows, ledger)
	require.Len(t, got, 3)

	assert.Equal(t, int64(0), got[0].EventsIngested, "a day with no row reads zero")
	assert.Equal(t, 0, got[0].DevicesPeak)
	assert.True(t, got[0].Complete, "every hour measured: zero is its final figure")

	assert.Equal(t, int64(7), got[1].EventsIngested)
	assert.Equal(t, 2.0, got[1].DevicesAvg())
	assert.True(t, got[1].Complete)

	assert.False(t, got[2].Complete, "five of 24 hours measured")
	for _, d := range got {
		assert.Equal(t, "acme", d.TenantId)
	}
}

// A day the rollup never measured is NOT complete, even long after it ended: a zero there means
// "not measured", and a bill must not read it as "used nothing". Nor is a day with one hour missing.
func TestFillUsageDaysAnUnmeasuredDayIsNotComplete(t *testing.T) {
	day := utc(2026, 11, 1, 0)
	rows := []tenantUsageRow{{Day: day, EventsIngested: 5, RolledUpAt: utc(2026, 11, 2, 1)}}
	got := fillUsageDays("acme", day, day.AddDate(0, 0, 1), rows, map[string]int64{"2026-11-01": usageFullDay &^ (1 << 13)})
	require.Len(t, got, 2)
	assert.False(t, got[0].Complete, "hour 13 was never measured")
	assert.False(t, got[1].Complete, "no ledger row at all")
	assert.True(t, errors.Is(ValidateUsageRange(day, day.AddDate(0, 0, -1)), ErrUsageRange))
}

func TestAnHourIsSettledOnlyAfterItsWindow(t *testing.T) {
	h := utc(2026, 11, 1, 11)
	assert.False(t, usageHourSettled(h, h.Add(time.Hour)), "just closed")
	assert.False(t, usageHourSettled(h, h.Add(time.Hour+UsageSettle-time.Second)))
	assert.True(t, usageHourSettled(h, h.Add(time.Hour+UsageSettle)))
}

// sqlmock matches queries across the entire pool. Reject reads on the pool itself so
// the test also catches either query escaping the transaction.
type usageSnapshotPool struct {
	*sql.DB
	options *sql.TxOptions
	begins  int
}

func (p *usageSnapshotPool) BeginTx(ctx context.Context, opts *sql.TxOptions) (*sql.Tx, error) {
	p.options = opts
	p.begins++
	return p.DB.BeginTx(ctx, opts)
}

func (*usageSnapshotPool) QueryContext(context.Context, string, ...any) (*sql.Rows, error) {
	return nil, errors.New("usage query ran outside the snapshot transaction")
}

func TestTenantEventUsageSnapshot(t *testing.T) {
	for _, stage := range []string{"success", "begin", "totals", "ledger", "dimensions", "fenced", "commit"} {
		t.Run(stage, func(t *testing.T) {
			sqldb, mock, err := sqlmock.New()
			require.NoError(t, err)
			t.Cleanup(func() { _ = sqldb.Close() })
			pool := &usageSnapshotPool{DB: sqldb}
			db, err := gorm.Open(postgres.New(postgres.Config{Conn: pool}), &gorm.Config{DisableAutomaticPing: true})
			require.NoError(t, err)
			require.NoError(t, rdb.RegisterTenantScoping(db))
			api := NewApi(&rdb.RdbManager{Database: db})
			day := utc(2026, 11, 1, 0)
			date := day.Format("2006-01-02")
			readErr := errors.New("database error at " + stage)

			begin := mock.ExpectBegin()
			switch stage {
			case "begin":
				begin.WillReturnError(readErr)
			default:
				totals := mock.ExpectQuery(`FROM "tenant_usage_daily".*"tenant_id" = \$3`).WithArgs(date, date, "acme")
				if stage == "totals" {
					totals.WillReturnError(readErr)
					mock.ExpectRollback()
					break
				}
				totals.WillReturnRows(sqlmock.NewRows([]string{"tenant_id", "day", "events_ingested"}).AddRow("acme", day, 3))
				ledger := mock.ExpectQuery(`FROM "event-management"\.tenant_usage_ledger`).WithArgs(date, date)
				if stage == "ledger" {
					ledger.WillReturnError(readErr)
					mock.ExpectRollback()
					break
				}
				ledger.WillReturnRows(sqlmock.NewRows([]string{"day", "hours"}).AddRow(day, usageFullDay&^(1<<23)))
				fence := mock.ExpectQuery(`FROM "purged_tenants".*token = \$1`).WithArgs("acme", 1)
				fenceRows := sqlmock.NewRows([]string{"token", "epoch", "completed_at"})
				if stage == "fenced" {
					fenceRows.AddRow("acme", day, nil)
				}
				fence.WillReturnRows(fenceRows)
				if stage != "fenced" {
					dimensions := mock.ExpectQuery(`FROM "tenant_usage_dimensions".*"tenant_id" = \$4`).
						WithArgs(date, date, time.Time{}, "acme")
					if stage == "dimensions" {
						dimensions.WillReturnError(readErr)
						mock.ExpectRollback()
						break
					}
					dimensions.WillReturnRows(sqlmock.NewRows([]string{"tenant_id", "day", "kind", "count"}).
						AddRow("acme", day, "commands_accepted", int64(0)).AddRow("acme", day, "registered_devices", int64(19)))
				}
				commit := mock.ExpectCommit()
				if stage == "commit" {
					commit.WillReturnError(readErr)
				}
			}

			got, err := api.TenantEventUsage(t.Context(), "acme", day, day)
			if stage == "success" || stage == "fenced" {
				require.NoError(t, err)
				want := TenantEventUsageDay{TenantId: "acme", Day: day, EventsIngested: 3}
				if stage == "success" {
					zero, count := int64(0), int64(19)
					want.RegisteredDevices, want.CommandsAccepted = &count, &zero
				}
				require.Equal(t, []TenantEventUsageDay{want}, got)
			} else {
				require.ErrorIs(t, err, readErr)
				require.Nil(t, got)
			}
			require.Equal(t, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}, pool.options)
			require.Equal(t, 1, pool.begins, "live usage must not open a second snapshot for dormant certificates")
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
