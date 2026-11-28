// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package backfill

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Real Timescale negative control: two half-hour refreshes cannot fill a
// one-hour aggregate bucket. A sub-hour cursor must never publish completeness.
func TestIntegrationHourlyRefreshRequiresWholeBucket(t *testing.T) {
	r := newRig(t, "houratomic")
	require.NoError(t, r.sys().Exec(`SELECT alter_job(job_id, scheduled => false)
 FROM timescaledb_information.jobs WHERE proc_name = 'policy_refresh_continuous_aggregate'
 AND hypertable_schema = 'event-management'`).Error)
	end := time.Now().UTC().Truncate(time.Hour).Add(-time.Hour)
	start := end.Add(-time.Hour)
	middle := start.Add(30 * time.Minute)
	r.insertReading("atomic", start.Add(10*time.Minute), "atomic-reading")
	require.NoError(t, r.sys().Exec(`CALL refresh_continuous_aggregate('event-management.measurement_rollups', NULL, NULL)`).Error)
	require.NoError(t, r.sys().Exec(`ALTER MATERIALIZED VIEW "event-management".measurement_rollups_1h SET (timescaledb.materialized_only = true)`).Error)
	require.NoError(t, r.sys().Exec(`UPDATE "event-management".rollup_levels SET complete_from = ? WHERE level = '1h'`, end).Error)
	for _, span := range [][2]time.Time{{start, middle}, {middle, end}} {
		err := r.sys().Exec(`CALL refresh_continuous_aggregate(?::regclass, ?::timestamptz, ?::timestamptz)`,
			rollupViewHourly, span[0], span[1]).Error
		var pgErr *pgconn.PgError
		require.ErrorAs(t, err, &pgErr)
		require.Equal(t, "22023", pgErr.Code)
		require.Contains(t, pgErr.Message, "refresh window too small")
	}
	var count int64
	query := `SELECT count(*) FROM "event-management".measurement_rollups_1h WHERE bucket >= ? AND bucket < ?`
	require.NoError(t, r.sys().Raw(query, start, end).Scan(&count).Error)
	require.Zero(t, count, "sub-hour refreshes leave the whole bucket missing")
	require.NoError(t, r.mgr.SingletonPassSession(context.Background(), lockName, func(db *gorm.DB) error {
		defer func() { _ = db.Exec(`RESET statement_timeout`).Error }()
		// Use the real pinned connection, including a pre-existing timeout.
		require.NoError(t, db.Exec(`SET statement_timeout = '1ms'`).Error)
		p := &hourlyDBProgress{db: db}
		require.NoError(t, p.refresh(context.Background(), start, end, 0))
		var timeout string
		require.NoError(t, db.Raw(`SELECT current_setting('statement_timeout')`).Scan(&timeout).Error)
		require.Equal(t, "0", timeout)
		return p.advance(context.Background(), end, start)
	}))
	require.NoError(t, r.sys().Raw(query, start, end).Scan(&count).Error)
	require.EqualValues(t, 1, count)
	var marker time.Time
	require.NoError(t, r.sys().Raw(`SELECT complete_from FROM "event-management".rollup_levels WHERE level = '1h'`).Scan(&marker).Error)
	require.True(t, start.Equal(marker))
}
