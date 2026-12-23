// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package bootstrap

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

func pauseTestSQL(conn *pgx.Conn) checkpointPSQL {
	return func(ctx context.Context, sql ...string) (string, error) {
		var out []string
		for _, q := range sql {
			var raw string
			if err := conn.QueryRow(ctx, q).Scan(&raw); err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return "", err
			}
			out = append(out, raw)
		}
		return strings.Join(out, "\n"), nil
	}
}

func TestInstanceDatabaseV2PauseRefusesIdleSession(t *testing.T) {
	ctx := t.Context()
	census, _ := superuserConn(t)
	run := pauseTestSQL(census)
	cfg := census.Config()
	cfg.RuntimeParams["application_name"] = "idle-pause-client"
	idle, err := pgx.ConnectConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(func() { idle.Close(context.Background()) })
	require.ErrorContains(t, provePauseSessions(ctx, run, true, []string{"expected-login"}), "idle-pause-client")
	require.NoError(t, provePauseSessions(ctx, run, true, []string{cfg.User}))
	require.ErrorContains(t, provePauseSessions(ctx, run, false, []string{cfg.User}), "idle-pause-client")
	require.NoError(t, idle.Close(ctx))
	require.NoError(t, provePauseSessions(ctx, run, false, nil))
	_, err = census.Exec(ctx, "BEGIN; SELECT 1; PREPARE TRANSACTION 'pause_test'")
	require.NoError(t, err)
	defer census.Exec(context.Background(), "ROLLBACK PREPARED 'pause_test'")
	require.ErrorContains(t, provePauseSessions(ctx, run, true, []string{cfg.User}), "prepared transaction pause_test")
	db := pauseDatabases{run, run}
	ids, err := db.primaries(ctx, [2]string{})
	require.NoError(t, err)
	ids[1] += "-changed"
	_, err = boundPauseSQL(run, ids[1])(ctx, "SELECT 1")
	require.ErrorContains(t, err, "identities changed")
}

func TestV2PauseRefusesStandby(t *testing.T) {
	url := os.Getenv("DCCTL_TEST_STANDBY_URL")
	if url == "" {
		t.Skip("set DCCTL_TEST_STANDBY_URL to a PostgreSQL standby")
	}
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer conn.Close(context.Background())
	run := pauseTestSQL(conn)
	_, err = (pauseDatabases{run, run}).primaries(t.Context(), [2]string{})
	require.ErrorContains(t, err, "standby")
}

func TestInstanceDatabaseV2PauseTimescale(t *testing.T) {
	ctx := t.Context()
	admin, base := superuserConn(t)
	_, err := admin.Exec(ctx, "CREATE DATABASE pause_jobs TEMPLATE template0")
	require.NoError(t, err)
	defer admin.Exec(context.Background(), "DROP DATABASE pause_jobs WITH (FORCE)")
	base.Path = "/pause_jobs"
	conn, err := pgx.Connect(ctx, base.String())
	require.NoError(t, err)
	defer conn.Close(context.Background())
	_, err = conn.Exec(ctx, `CREATE EXTENSION timescaledb;
		CREATE PROCEDURE pause_test_job(job_id int, config jsonb) LANGUAGE plpgsql AS $$
		BEGIN PERFORM set_config('application_name', 'renamed-pause-worker', false); PERFORM pg_sleep(60); END; $$`)
	require.NoError(t, err)
	var on, off int32
	require.NoError(t, conn.QueryRow(ctx, "SELECT add_job('pause_test_job', '1 day', initial_start => now() + interval '1 day')").Scan(&on))
	require.NoError(t, conn.QueryRow(ctx, "SELECT add_job('pause_test_job', '1 day', scheduled => false)").Scan(&off))

	// The launcher gives a new database its scheduler only while a worker slot is free, and
	// retries as much as a minute later. Ask for it here, so that a full server fails by name.
	var started bool
	require.NoError(t, conn.QueryRow(ctx, "SELECT _timescaledb_functions.start_background_workers()").Scan(&started))
	require.True(t, started, "no background worker slot is free for the job scheduler")

	run := pauseTestSQL(conn)
	db := pauseDatabases{run, run}
	ids, err := db.primaries(ctx, [2]string{})
	require.NoError(t, err)
	state, err := pauseJobs(ctx, run)
	require.NoError(t, err)
	require.NoError(t, waitPauseJobs(ctx, run, 20*time.Second))
	record := pauseRecord{Servers: ids, Jobs: state.Jobs}
	// Launch after preflight and before the committed disable.
	_, err = conn.Exec(ctx, "SELECT alter_job($1, next_start => now())", on)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		var exists bool
		return conn.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE application_name = 'renamed-pause-worker')").Scan(&exists) == nil && exists
	}, 90*time.Second, 100*time.Millisecond, "TimescaleDB never started the job")
	require.ErrorContains(t, waitPauseJobs(ctx, run, 50*time.Millisecond), "drain")
	p, _, _ := pauseFixture(t)
	require.NoError(t, p.setPauseJobs(ctx, run, record, false))
	require.NoError(t, waitPauseJobs(ctx, run, 20*time.Second))
	require.NoError(t, db.prove(ctx, "pause_jobs", record))
	_, err = conn.Exec(ctx, "SELECT delete_job($1)", off)
	require.NoError(t, err)
	require.NoError(t, p.setPauseJobs(ctx, run, record, true))
	require.NoError(t, db.restoredJobs(ctx, record))
}
