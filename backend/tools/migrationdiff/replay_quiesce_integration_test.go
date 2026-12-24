// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package main

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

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
