// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package main

import (
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// ensureOwnScheduler makes sure the database db is connected to has a TimescaleDB job scheduler
// running, whatever else is on the server. Every database with the extension holds one scheduler
// from the server's pool of timescaledb.max_background_workers (16 unless set), and this package
// leaves databases behind: lockFixture's are never dropped, and a finished test's other databases
// can outlive it. On a server that has used up its pool a new database's scheduler never starts,
// and the policy never runs. The package's tests run one after another, so every other database
// on the server is idle: stop their schedulers (the data is untouched, and a test that needs jobs
// starts its own), then wait for this database's own to be up.
func ensureOwnScheduler(t *testing.T, db *gorm.DB) {
	t.Helper()
	host, port := os.Getenv("DC_IT_PGHOST"), 5432
	if host == "" {
		host = "127.0.0.1"
	}
	if p := os.Getenv("DC_IT_PGPORT"); p != "" {
		n, err := strconv.Atoi(p)
		require.NoError(t, err)
		port = n
	}
	var own string
	require.NoError(t, db.Raw("SELECT current_database()").Scan(&own).Error)
	var others []string
	require.NoError(t, db.Raw(`SELECT datname FROM pg_database WHERE datallowconn AND NOT datistemplate AND datname <> ?`, own).Scan(&others).Error)
	for _, name := range others {
		other, err := openDatabase(host, port, "postgres", "postgres", name)
		require.NoError(t, err)
		var has int64
		require.NoError(t, other.Raw("SELECT count(*) FROM pg_extension WHERE extname = 'timescaledb'").Scan(&has).Error)
		if has > 0 {
			require.NoError(t, other.Exec("SELECT _timescaledb_functions.stop_background_workers()").Error)
		}
		closeDatabase(other)
	}
	require.NoError(t, db.Exec("SELECT _timescaledb_functions.start_background_workers()").Error)
	var schedulers int64
	require.Eventually(t, func() bool {
		return db.Raw(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database()
			AND backend_type = 'TimescaleDB Background Worker Scheduler'`).Scan(&schedulers).Error == nil && schedulers > 0
	}, 15*time.Second, 100*time.Millisecond, "no scheduler for this database even with every other database's stopped: "+
		"the server's worker pool is spent by something that is not idle")
}

// The refresh policy a chain installs runs by itself, and that is what the replay must stop.
// The control half shows the policy does run when nothing stops it, so the stopped half
// cannot pass by the job never having run in this database.
func TestQuiesceStopsTheRefreshPolicy(t *testing.T) {
	db, apply := newUpgradeDatabase(t, "event-management")
	for _, a := range areas {
		if a.name == "event-management" {
			require.NoError(t, apply(t.Context(), a.migrations))
		}
	}
	ensureOwnScheduler(t, db)
	runs := func() int64 {
		var n int64
		require.NoError(t, db.Raw(`SELECT coalesce(sum(s.total_runs), 0) FROM timescaledb_information.jobs j
			JOIN timescaledb_information.job_stats s ON s.job_id = j.job_id
			WHERE j.proc_name = 'policy_refresh_continuous_aggregate'`).Scan(&n).Error)
		return n
	}
	require.NoError(t, db.Exec(`SELECT public.alter_job(job_id, schedule_interval => INTERVAL '1 second', next_start => now())
		FROM timescaledb_information.jobs WHERE proc_name = 'policy_refresh_continuous_aggregate'`).Error)
	start := runs()
	require.Eventually(t, func() bool { return runs() > start }, 30*time.Second, 200*time.Millisecond,
		"control: the refresh policy never ran, so a stopped policy proves nothing")

	require.NoError(t, quiesceTimescaleJobs(db))
	stopped := runs()
	time.Sleep(4 * time.Second) // sleep-ok: nothing may run in this window
	require.Equal(t, stopped, runs(), "the refresh policy ran after the jobs were stopped")
}
