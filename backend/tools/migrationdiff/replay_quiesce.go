// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"fmt"
	"time"

	"gorm.io/gorm"
)

// quiesceWait bounds how long the replay waits for a TimescaleDB worker to finish.
const quiesceWait = 30 * time.Second

// 🔴 WHY THE REPLAY STOPS THE BACKGROUND JOBS FIRST.
//
// A migration that creates a continuous aggregate also adds its refresh policy, which runs
// every minute. Replay runs such a migration a second time on the same database, and its
// own `CALL refresh_continuous_aggregate` is refused with "due to a concurrent refresh"
// (SQLSTATE 55P03) when the policy's job happens to be refreshing at that moment. Nothing is
// wrong with the migration: the refusal is a worker the harness left running, and the harness
// is the party that must stop it. The migration is not edited and the error is not retried.
//
// The scheduler is stopped for the replay database, then its workers are waited for until
// none is left, so a refresh that had already started has released its lock. Replay judges
// the schema and the catalog, never what a job did, so no job is needed.
type jobQuiescer struct {
	hasExtension func() (bool, error)
	stop         func() error
	workers      func() (int, error)
	sleep        func(time.Duration)
	wait         time.Duration
}

func (q jobQuiescer) quiesce() error {
	has, err := q.hasExtension()
	if err != nil {
		return fmt.Errorf("looking for the timescaledb extension: %w", err)
	}
	if !has {
		return nil
	}
	if err := q.stop(); err != nil {
		return fmt.Errorf("stopping the background workers: %w", err)
	}
	const step = 100 * time.Millisecond
	for waited := time.Duration(0); ; waited += step {
		n, err := q.workers()
		if err != nil {
			return fmt.Errorf("counting the background workers: %w", err)
		}
		if n == 0 {
			return nil
		}
		if waited >= q.wait {
			return fmt.Errorf("%d TimescaleDB background worker(s) still running %s after they were stopped", n, q.wait)
		}
		q.sleep(step)
	}
}

// quiesceTimescaleJobs stops the TimescaleDB jobs of the database the handle is connected to.
func quiesceTimescaleJobs(admin *gorm.DB) error {
	return jobQuiescer{
		hasExtension: func() (bool, error) {
			var n int64
			err := admin.Raw("SELECT count(*) FROM pg_extension WHERE extname = 'timescaledb'").Scan(&n).Error
			return n > 0, err
		},
		stop: func() error {
			return admin.Exec("SELECT _timescaledb_functions.stop_background_workers()").Error
		},
		workers: func() (int, error) {
			var n int64
			err := admin.Raw(`SELECT count(*) FROM pg_stat_activity
				WHERE datname = current_database() AND backend_type LIKE 'TimescaleDB Background Worker%'
				AND backend_type <> 'TimescaleDB Background Worker Launcher'`).Scan(&n).Error
			return int(n), err
		},
		sleep: time.Sleep,
		wait:  quiesceWait,
	}.quiesce()
}
