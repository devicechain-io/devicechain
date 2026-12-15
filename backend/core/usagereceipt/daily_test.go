// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package usagereceipt

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

type dailyReceipt struct {
	TenantId   string
	AdmittedAt time.Time
}

func (dailyReceipt) TableName() string { return "daily_receipts" }

func TestDailyUTCWriteBoundaries(t *testing.T) {
	db := erasureArea(t)
	sys := core.WithSystemContext(t.Context())
	require.NoError(t, db.WithContext(sys).AutoMigrate(&dailyReceipt{}))
	live := &rdb.RdbManager{Database: db}
	start := time.Date(2024, 2, 28, 0, 0, 0, 0, time.UTC)
	midnight := start.AddDate(0, 0, 1)
	last := start.AddDate(0, 0, 3)
	require.NoError(t, db.WithContext(sys).Create(&[]dailyReceipt{
		{"acme", start.Add(-time.Microsecond)},
		{"acme", start},
		{"acme", midnight.Add(-time.Microsecond)},
		{"acme", midnight},
		{"other", midnight},
		{"acme", last.AddDate(0, 0, 1).Add(-time.Microsecond)},
		{"acme", last.AddDate(0, 0, 1)},
	}).Error)

	// Both input dates differ from their UTC dates in the caller's zone.
	from := start.Add(time.Hour).In(time.FixedZone("west", -8*3600))
	to := last.Add(23 * time.Hour).In(time.FixedZone("east", 8*3600))
	days, err := ReadDaily(sys, live, &dailyReceipt{}, "acme", from, to)
	require.NoError(t, err)
	require.Equal(t, []UsageDay{
		{"acme", start, 2, "LOWER_BOUND"},
		{"acme", midnight, 1, "LOWER_BOUND"},
		{"acme", start.AddDate(0, 0, 2), 0, "LOWER_BOUND"},
		{"acme", last, 1, "LOWER_BOUND"},
	}, days)
}

func TestDailyRangeAndTenant(t *testing.T) {
	db := erasureArea(t)
	live := &rdb.RdbManager{Database: db}
	ctx := core.WithTenant(t.Context(), "acme")
	start := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, pair := range [][2]time.Time{
		{{}, start}, {start, {}}, {start, start.AddDate(0, 0, -1)}, {start, start.AddDate(0, 0, 366)},
	} {
		days, err := ReadDaily(ctx, live, &dailyReceipt{}, "acme", pair[0], pair[1])
		require.ErrorIs(t, err, ErrUsageRange)
		require.Nil(t, days)
	}
	// A missing table must not look like an empty day.
	days, err := ReadDaily(ctx, live, &dailyReceipt{}, "acme", start, start)
	require.Error(t, err)
	require.Nil(t, days)

	require.NoError(t, db.WithContext(core.WithSystemContext(ctx)).AutoMigrate(&dailyReceipt{}))
	_, err = ReadDaily(ctx, live, &dailyReceipt{}, "", start, start)
	require.ErrorIs(t, err, core.ErrNoTenant)
	_, err = ReadDaily(ctx, live, &dailyReceipt{}, "other", start, start)
	require.Error(t, err)
	days, err = ReadDaily(ctx, live, &dailyReceipt{}, "acme", start, start.AddDate(0, 0, 365))
	require.NoError(t, err)
	require.Len(t, days, 366)
	for i, day := range days {
		require.Equal(t, UsageDay{"acme", start.AddDate(0, 0, i), 0, "LOWER_BOUND"}, day)
	}
}

// Exercise the PostgreSQL query builder even when integration tests are off.
func TestDailyPostgresQuery(t *testing.T) {
	db, err := gorm.Open(postgres.New(postgres.Config{Conn: struct{ gorm.ConnPool }{}}), &gorm.Config{DryRun: true})
	require.NoError(t, err)
	require.NoError(t, rdb.RegisterTenantScoping(db))
	var query string
	var args []any
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:daily", func(tx *gorm.DB) {
		query = tx.Statement.SQL.String()
		args = tx.Statement.Vars
	}))
	start := time.Date(2024, 3, 10, 0, 0, 0, 0, time.UTC)
	_, err = ReadDaily(core.WithSystemContext(t.Context()), &rdb.RdbManager{Database: db}, &dailyReceipt{}, "acme", start, start)
	require.NoError(t, err)
	require.Contains(t, query, "admitted_at AT TIME ZONE 'UTC'")
	require.Contains(t, query, "tenant_id")
	require.Contains(t, query, "admitted_at < $2")
	require.Equal(t, []any{start, start.AddDate(0, 0, 1), "acme"}, args)
}
