// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestUsageSweepKeepsAll24HoursAfterDowntime(t *testing.T) {
	db, api, sweep := usageSweepFixture(t)
	day := time.Date(2026, 10, 12, 0, 0, 0, 0, time.UTC)
	now := day.AddDate(0, 0, 4)
	seedUsageCursor(t, db, day)
	for h := range 24 {
		seedSweepEvent(t, db, fmt.Sprintf("dev-%d", h), day.Add(time.Duration(h)*time.Hour))
	}
	seedSweepEvent(t, db, "peak", day.Add(time.Minute))

	for pass := 1; pass <= 4; pass++ {
		// Each pass can run on a different replica, carrying only the persisted cursor.
		require.NoError(t, sweep(now, now).RunOnce(t.Context()))
		days, err := api.TenantEventUsage(t.Context(), "acme", day, day)
		require.NoError(t, err)
		require.Len(t, days, 1)
		want := 6*pass + 1
		assert.EqualValues(t, want, days[0].EventsIngested, "pass %d", pass)
		assert.Equal(t, want, days[0].DevicesActive, "pass %d", pass)
		assert.Equal(t, 2, days[0].DevicesPeak, "pass %d", pass)
		assert.EqualValues(t, want, days[0].DeviceHours, "pass %d", pass)
		assert.Equal(t, pass == 4, days[0].Complete)
	}
	var working int64
	require.NoError(t, db.Raw(`SELECT (SELECT count(*) FROM "event-management".tenant_usage_hourly) +
		(SELECT count(*) FROM "event-management".tenant_usage_devices)`).Scan(&working).Error)
	assert.Zero(t, working, "the old day is pruned once complete")
}

func TestUsageSweepIgnoresFastDatabaseClock(t *testing.T) {
	db, api, sweep := usageSweepFixture(t)
	hour := time.Date(2026, 10, 12, 23, 0, 0, 0, time.UTC)
	early := hour.Add(55 * time.Minute)
	skew := 20 * time.Minute
	seedUsageCursor(t, db, hour)
	seedSweepEvent(t, db, "early", hour)

	// The database clock is ahead of real time; the application clock is right.
	require.NoError(t, sweep(early.Add(skew), early).RunOnce(t.Context()))
	var next time.Time
	require.NoError(t, db.Raw(`SELECT next_hour FROM "event-management".tenant_usage_state WHERE name = 'hourly'`).Scan(&next).Error)
	assert.True(t, next.Equal(hour), "application time still has this hour open, cursor advanced to %s", next)

	seedSweepEvent(t, db, "late", hour.Add(59*time.Minute))
	settled := hour.Add(time.Hour + model.UsageSettle)
	require.NoError(t, sweep(settled, settled).RunOnce(t.Context()))
	day := hour.Truncate(24 * time.Hour)
	days, err := api.TenantEventUsage(t.Context(), "acme", day, day)
	require.NoError(t, err)
	require.Len(t, days, 1)
	assert.EqualValues(t, 2, days[0].EventsIngested)
}

func TestUsageSweepIgnoresFastApplicationClock(t *testing.T) {
	db, api, sweep := usageSweepFixture(t)
	hour := time.Date(2026, 10, 12, 23, 0, 0, 0, time.UTC)
	early := hour.Add(55 * time.Minute)
	skew := 20 * time.Minute
	seedUsageCursor(t, db, hour)
	seedSweepEvent(t, db, "early", hour)

	require.NoError(t, sweep(early, early.Add(skew)).RunOnce(t.Context()))
	var next time.Time
	require.NoError(t, db.Raw(`SELECT next_hour FROM "event-management".tenant_usage_state WHERE name = 'hourly'`).Scan(&next).Error)
	assert.True(t, next.Equal(hour), "database time still has this hour open, cursor advanced to %s", next)

	seedSweepEvent(t, db, "late", hour.Add(59*time.Minute))
	settled := hour.Add(time.Hour + model.UsageSettle)
	require.NoError(t, sweep(settled, settled.Add(skew)).RunOnce(t.Context()))
	day := hour.Truncate(24 * time.Hour)
	days, err := api.TenantEventUsage(t.Context(), "acme", day, day)
	require.NoError(t, err)
	require.Len(t, days, 1)
	assert.EqualValues(t, 2, days[0].EventsIngested)
}

func usageSweepFixture(t *testing.T) (*gorm.DB, *model.Api, func(time.Time, time.Time) *UsageRollupSweep) {
	t.Helper()
	if os.Getenv("DC_IT_PGPORT") == "" && os.Getenv("DC_IT_PGHOST") == "" {
		t.Skip("set DC_IT_PGPORT or DC_IT_PGHOST to run against TimescaleDB")
	}
	// A database of its own: this fixture truncates the usage tables, which would
	// destroy another run's rows on a shared instance database.
	instance := "emusagesweep" + strconv.FormatInt(time.Now().UnixNano(), 36)
	dropInstanceDatabase(t, instance) // registered first, so it runs after the pool closes
	mgr := newEventPostgresManager(t, instance)
	db := mgr.DB(core.WithSystemContext(t.Context()))
	api := model.NewApi(mgr)
	var databaseNow time.Time
	// Keep the wall-clock query on the real locked PostgreSQL session, with a deterministic result.
	require.NoError(t, db.Callback().Row().Before("gorm:row").Register("test:usage_clock", func(tx *gorm.DB) {
		if tx.Statement.SQL.String() == "SELECT clock_timestamp()" {
			tx.Statement.SQL.Reset()
			tx.Statement.SQL.WriteString("SELECT $1::timestamptz")
			tx.Statement.Vars = []any{databaseNow}
		}
	}))
	return db, api, func(dbNow, appNow time.Time) *UsageRollupSweep {
		databaseNow = dbNow
		return sweepAt(api, mgr, appNow)
	}
}

func dropInstanceDatabase(t *testing.T, name string) {
	t.Helper()
	t.Cleanup(func() {
		env := func(key, fallback string) string {
			if value := os.Getenv(key); value != "" {
				return value
			}
			return fallback
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		conn, err := pgx.Connect(ctx, fmt.Sprintf("postgres://%s:%s@%s:%s/postgres",
			env("DC_IT_PGUSER", "postgres"), env("DC_IT_PGPASSWORD", "postgres"),
			env("DC_IT_PGHOST", "localhost"), env("DC_IT_PGPORT", "5432")))
		if err != nil {
			t.Logf("drop %s: connect: %v", name, err)
			return
		}
		defer conn.Close(context.Background())
		if _, err := conn.Exec(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)"); err != nil {
			t.Logf("drop %s: %v", name, err)
		}
	})
}

func seedUsageCursor(t *testing.T, db *gorm.DB, next time.Time) {
	t.Helper()
	require.NoError(t, db.Exec(`INSERT INTO "event-management".tenant_usage_state (name, next_hour, updated_at)
		VALUES ('hourly', ?, ?)`, next, next).Error)
}

func seedSweepEvent(t *testing.T, db *gorm.DB, device string, at time.Time) {
	t.Helper()
	require.NoError(t, db.Exec(`INSERT INTO "event-management".events
		(tenant_id, event_id, device_token, event_type, occurred_time, source, processed_time)
		VALUES ('acme', ?, ?, 2, ?, 'it', ?)`, []byte(device), device, at, at).Error)
}
