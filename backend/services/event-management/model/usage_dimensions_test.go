// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/devicechain-io/dc-microservice/usagefeed"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func TestImportUsageDimensionsSealedAndFenced(t *testing.T) {
	day := utc(2026, 11, 3, 0)
	for _, tc := range []struct {
		name                    string
		kind                    string
		sourceEpoch, localEpoch time.Time
		fenced                  bool
		count                   *int64
		want                    string
	}{
		{name: "first import and replay", count: new(int64)},
		{name: "balance on the cut day", kind: registeredDevices, sourceEpoch: day.Add(12 * time.Hour), localEpoch: day.Add(12 * time.Hour), count: new(int64)},
		{name: "active purge", fenced: true, sourceEpoch: day.AddDate(0, 0, -2), localEpoch: day.AddDate(0, 0, -2), count: new(int64), want: "has been deleted"},
		{name: "token reused", localEpoch: day.AddDate(0, 0, -2), count: new(int64), want: "different tenant incarnation"},
		{name: "flow on the cut day", sourceEpoch: day.Add(12 * time.Hour), localEpoch: day.Add(12 * time.Hour), count: new(int64), want: "invalid sealed usage day"},
		{name: "balance before the cut day", kind: registeredDevices, sourceEpoch: day.AddDate(0, 0, 1), localEpoch: day.AddDate(0, 0, 1), count: new(int64), want: "invalid sealed usage day"},
		{name: "missing count", want: "invalid sealed usage day"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			kind := tc.kind
			if kind == "" {
				kind = commandsAccepted
			}
			rejected := tc.want == "invalid sealed usage day"
			sqldb, mock, err := sqlmock.New()
			require.NoError(t, err)
			t.Cleanup(func() { _ = sqldb.Close() })
			db, err := gorm.Open(postgres.New(postgres.Config{Conn: sqldb}), &gorm.Config{DisableAutomaticPing: true})
			require.NoError(t, err)
			require.NoError(t, rdb.RegisterTenantScoping(db))
			api := NewApi(&rdb.RdbManager{Database: db})
			report := usagefeed.Report{Tenant: "acme", Epoch: &tc.sourceEpoch,
				Days: []usagefeed.Day{{Day: day.Format(usagefeed.DayLayout), Count: tc.count}}}
			passes := 1
			if tc.want == "" {
				passes = 2
			}
			for i := range passes {
				if !rejected {
					mock.ExpectBegin()
					mock.ExpectExec(`LOCK TABLE "event-management"\.purged_tenants IN SHARE MODE`).WillReturnResult(sqlmock.NewResult(0, 0))
					fenceRows := sqlmock.NewRows([]string{"token", "epoch", "completed_at"})
					if tc.fenced {
						fenceRows.AddRow("acme", tc.localEpoch, nil)
					} else if !tc.localEpoch.IsZero() {
						fenceRows.AddRow("acme", tc.localEpoch, day)
					}
					mock.ExpectQuery(`FROM "purged_tenants".*token = \$1`).WithArgs("acme", 1).WillReturnRows(fenceRows)
					if tc.want == "" {
						mock.ExpectExec(`INSERT INTO "tenant_usage_dimensions".*ON CONFLICT DO NOTHING`).
							WithArgs("acme", day, kind, tc.localEpoch, int64(0)).WillReturnResult(sqlmock.NewResult(0, int64(1-i)))
						mock.ExpectCommit()
					} else {
						mock.ExpectRollback()
					}
				}
				err := api.importUsageDimensions(t.Context(), kind, "acme", day, day, report)
				if tc.want == "" {
					require.NoError(t, err)
				} else {
					require.ErrorContains(t, err, tc.want)
				}
				require.NoError(t, mock.ExpectationsWereMet())
			}
		})
	}
}

func TestPurgeSweepsBothImportedDimensionsForOnlyTheTargetTenant(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.Exec(`ATTACH DATABASE ':memory:' AS "event-management"`).Error)
	for _, m := range Migrations {
		if m.ID == "20270201120000" {
			require.NoError(t, m.Migrate(db))
		}
	}
	require.NoError(t, db.Exec(`INSERT INTO "event-management".tenant_usage_dimensions (tenant_id, day, kind, epoch, count)
		VALUES ('acme', '2026-11-03', 'registered_devices', '2026-10-01', 8),
		       ('acme', '2026-11-03', 'commands_accepted', '2026-10-01', 0),
		       ('beta', '2026-11-03', 'commands_accepted', '2026-10-01', 2)`).Error)
	plan := &tenantpurge.Plan{Entries: []tenantpurge.Entry{{
		Table: tenantpurge.Table{Schema: "event-management", Name: "tenant_usage_dimensions"},
		Class: tenantpurge.ClassDirect, Column: "tenant_id",
	}}}
	res, err := tenantpurge.Sweep(t.Context(), db, plan, "acme", time.Now().UTC(), nil)
	require.NoError(t, err)
	require.EqualValues(t, 2, res.Rows)
	var tenants []string
	require.NoError(t, db.Raw(`SELECT tenant_id FROM "event-management".tenant_usage_dimensions`).Scan(&tenants).Error)
	require.Equal(t, []string{"beta"}, tenants)
}
