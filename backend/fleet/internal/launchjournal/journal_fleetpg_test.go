// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package launchjournal

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/devicechain-io/dc-fleet/internal/pgtest"
	"github.com/devicechain-io/dc-fleet/opjournal"
	"github.com/devicechain-io/dc-fleet/schema"
	"github.com/devicechain-io/dc-fleet/writerslot"
)

func launchDB(t *testing.T) *pgtest.Env {
	t.Helper()
	env := pgtest.OpenArea(t, "fleet")
	db := env.Gorm
	require.NoError(t, gormigrate.New(db, gormigrate.DefaultOptions, schema.Migrations).Migrate())
	require.NoError(t, db.Exec("INSERT INTO provider_projects (id) VALUES ('p'),('other')").Error)
	insertIdentity(t, db, request().ClusterUID, request().CloudName, "abcdefghijklmnopqrstuvwxyz")
	return env
}

func insertIdentity(t *testing.T, db *gorm.DB, uid, name, nonce string) {
	t.Helper()
	require.NoError(t, db.Exec(`INSERT INTO cloud_identities (cluster_uid, onboarding_id, management_mode, cloud,
		project_id, location, cloud_name, ownership_nonce, state_backend, state_ref, data_class,
		intent_recorded_at, created_at, updated_at)
		VALUES (?, gen_random_uuid(), 'managed', 'gke', 'cloud-project', 'us-central1', ?,
		?, 'pg', 'state', 'retained', now(), now(), now())`, uid, name, nonce).Error)
}

func TestFleetPGLaunchRace(t *testing.T) {
	for _, duplicate := range []bool{false, true} {
		env := launchDB(t)
		start := make(chan struct{})
		type result struct {
			row Launch
			err error
		}
		results := make(chan result, 2)
		for i, db := range []*gorm.DB{env.Gorm, env.ConnectArea(t, "fleet")} {
			in := request()
			if !duplicate && i == 1 {
				in.RequestID = "second"
			}
			go func() {
				<-start
				row, err := New(db).Request(t.Context(), in)
				results <- result{row, err}
			}()
		}
		close(start)
		a, b := <-results, <-results
		if a.err != nil {
			a, b = b, a
		}
		require.NoError(t, a.err)
		require.Equal(t, Requested, a.row.State)
		if duplicate {
			require.NoError(t, b.err)
			require.Equal(t, a.row.ID, b.row.ID)
		} else {
			require.ErrorIs(t, b.err, ErrActive)
		}
	}
}

// manager is the real writer API: the only way operations are recorded in these tests.
func manager(t *testing.T, db *gorm.DB) *writerslot.Manager {
	t.Helper()
	m, err := writerslot.NewManager(db, "manager", writerslot.Config{})
	require.NoError(t, err)
	require.NoError(t, m.Take(t.Context(), time.Hour))
	return m
}

var runs int

// createRun inserts a CREATE run of the cluster that carries requestID.
func createRun(t *testing.T, db *gorm.DB, requestID string) string {
	t.Helper()
	runs++
	var uid string
	require.NoError(t, db.Raw(`INSERT INTO runs (run_uid, cluster_uid, epoch, request_id, actor_id, actor_issuer, kind, phase,
			credential_mode, cloud_identity_role, cloud_principal, ksa_token_ttl_s, sts_token_ttl_s,
			access_token_ttl_s, manager_lease_epoch)
		VALUES (gen_random_uuid(), ?, ?, ?, 'a', 'issuer', 'CREATE', 'RUNNING', 'kind_jwks', 'apply',
			'sa', 60, 60, 60, 1) RETURNING run_uid`, request().ClusterUID, runs, requestID).Scan(&uid).Error)
	return uid
}

func seen(source, name, status, run string) writerslot.CloudOperation {
	return writerslot.CloudOperation{Name: name, Type: operationCreate, Status: status, Source: source, RunUID: run}
}

func record(t *testing.T, m *writerslot.Manager, ops ...writerslot.CloudOperation) {
	t.Helper()
	for _, op := range ops {
		require.NoError(t, m.RecordOperation(t.Context(), request().ClusterUID, op))
	}
}

func answer(name string) func(context.Context) (string, error) {
	return func(context.Context) (string, error) { return name, nil }
}

// requested commits a launch and, when dispatched, an answer that is not settled yet.
func requested(t *testing.T, s *Store, in Request) Launch {
	t.Helper()
	row, err := s.Request(t.Context(), in)
	require.NoError(t, err)
	return row
}

func requireState(t *testing.T, s *Store, id string, want State) Launch {
	t.Helper()
	row, err := s.Get(t.Context(), "p", id)
	require.NoError(t, err)
	require.Equal(t, want, row.State)
	return row
}

func refusedWith(t *testing.T, err error, code, message string) {
	t.Helper()
	var pg *pgconn.PgError
	require.ErrorAs(t, err, &pg)
	require.Equal(t, code, pg.Code, pg.Message)
	require.Contains(t, pg.Message, message)
}

const observer, runner = writerslot.SourceObserverList, writerslot.SourceRunnerLog

func TestFleetPGLaunchCrashAndReplay(t *testing.T) {
	ctx := t.Context()
	env := launchDB(t)
	db := env.Gorm
	s, restart := New(db), New(env.ConnectArea(t, "fleet"))
	in := request()
	id := requested(t, s, in).ID
	_, err := s.Get(ctx, "other", id)
	require.ErrorIs(t, err, opjournal.ErrNotFound)
	for _, change := range []func(*Request){
		func(r *Request) { r.Shape = "large" },
		func(r *Request) { r.Location = "other" },
		func(r *Request) { r.Requester.Sid = "other" },
	} {
		changed := in
		change(&changed)
		_, err := s.Request(ctx, changed)
		require.ErrorIs(t, err, opjournal.ErrRequestReused)
	}
	never := func(context.Context) (string, error) {
		t.Fatal("unexpected submission")
		return "", nil
	}
	require.ErrorIs(t, s.Dispatch(ctx, "other", id, never), opjournal.ErrNotFound)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		require.ErrorIs(t, New(tx).Dispatch(ctx, "p", id, never), opjournal.ErrInvalid)
		return nil
	}))
	// Between the request and the dispatch the identity must stay what it was.
	for column, values := range map[string][2]string{
		"location": {"'other'", "'us-central1'"}, "cloud_name": {"'other'", "'" + in.CloudName + "'"},
		"project_id": {"'other'", "'cloud-project'"}, "tombstoned_at": {"now()", "NULL"}, "lifecycle": {"'ACTIVE'", "'INTENT'"},
	} {
		require.NoError(t, db.Exec("UPDATE cloud_identities SET "+column+" = "+values[0]).Error)
		require.ErrorIs(t, s.Dispatch(ctx, "p", id, never), opjournal.ErrStale, column)
		require.NoError(t, db.Exec("UPDATE cloud_identities SET "+column+" = "+values[1]).Error)
	}
	require.PanicsWithValue(t, "crash", func() {
		_ = s.Dispatch(ctx, "p", id, func(context.Context) (string, error) {
			requireState(t, restart, id, Unknown)
			panic("crash")
		})
	})
	require.NoError(t, db.Exec("DROP INDEX uix_provider_cluster_launches_target").Error)
	for _, migration := range schema.Migrations[1:] {
		require.NoError(t, migration.Migrate(db))
		require.NoError(t, migration.Migrate(db))
	}
	row := requested(t, restart, in)
	require.Equal(t, id, row.ID)
	require.Equal(t, Unknown, row.State)
	require.ErrorIs(t, restart.Dispatch(ctx, "p", id, never), opjournal.ErrIllegalTransition)
	in.RequestID = "second"
	_, err = restart.Request(ctx, in)
	require.ErrorIs(t, err, ErrActive)

	// The response was lost. Only the writer's evidence can settle the launch.
	require.ErrorIs(t, restart.Reconcile(ctx, "p", id), ErrUnknown)
	m := manager(t, db)
	run := createRun(t, db, id)
	record(t, m, seen(observer, "create", writerslot.OpRunning, run))
	require.ErrorIs(t, restart.Reconcile(ctx, "p", id), ErrUnknown)
	record(t, m, seen(observer, "create", writerslot.OpDone, ""))
	require.ErrorIs(t, restart.Reconcile(ctx, "other", id), opjournal.ErrNotFound)
	require.NoError(t, restart.Reconcile(ctx, "p", id))
	row = requireState(t, restart, id, Succeeded)
	require.Equal(t, "create", *row.OperationName)
	require.NotNil(t, row.OperationID)
	require.ErrorIs(t, restart.Dispatch(ctx, "p", id, never), opjournal.ErrIllegalTransition)
	require.ErrorIs(t, restart.Reconcile(ctx, "p", id), opjournal.ErrIllegalTransition)
	var events []string
	require.NoError(t, db.Raw(`SELECT state FROM provider_cluster_launch_events
		WHERE launch_id = ? ORDER BY seq`, id).Scan(&events).Error)
	require.Equal(t, []string{"REQUESTED", "UNKNOWN", "SUCCEEDED"}, events)
}

func TestFleetPGLaunchTombstonedIdentity(t *testing.T) {
	db := launchDB(t).Gorm
	require.NoError(t, db.Exec("UPDATE cloud_identities SET tombstoned_at = now()").Error)
	_, err := New(db).Request(t.Context(), request())
	require.ErrorIs(t, err, opjournal.ErrNotFound)
}

// The identity stays INTENT after a successful create, so only the launch itself can refuse
// the next one. A failure, once reconciled, gives the target back.
func TestFleetPGLaunchHoldsItsTarget(t *testing.T) {
	for _, outcome := range []State{Succeeded, Failed} {
		t.Run(string(outcome), func(t *testing.T) {
			ctx := t.Context()
			db := launchDB(t).Gorm
			s, m := New(db), manager(t, db)
			first := requested(t, s, request())
			require.NoError(t, s.Dispatch(ctx, "p", first.ID, func(context.Context) (string, error) {
				op := seen(observer, "create", writerslot.OpDone, createRun(t, db, first.ID))
				if outcome == Failed {
					op.ErrorCode = "DENIED"
				}
				record(t, m, op)
				if outcome == Failed {
					require.NoError(t, m.ResolveOperation(ctx, request().ClusterUID, "create", writerslot.ResolutionReconciled))
				}
				return "create", nil
			}))
			requireState(t, s, first.ID, outcome)
			require.Equal(t, first.ID, requested(t, s, request()).ID)

			again := request()
			again.RequestID = "second"
			second, err := s.Request(ctx, again)
			if outcome == Succeeded {
				require.ErrorIs(t, err, ErrActive)
				// The cluster itself is held, not only the cloud name it was created under.
				require.NoError(t, db.Exec("UPDATE cloud_identities SET cloud_name = 'dcf-renamed'").Error)
				again.CloudName = "dcf-renamed"
				_, err = s.Request(ctx, again)
				require.ErrorIs(t, err, ErrActive)
				return
			}
			require.NoError(t, err)
			require.NotEqual(t, first.ID, second.ID)
			// The failed create is accounted for, so it does not cloud the second one.
			require.NoError(t, s.Dispatch(ctx, "p", second.ID, func(context.Context) (string, error) {
				record(t, m, seen(observer, "create-2", writerslot.OpDone, createRun(t, db, second.ID)))
				return "create-2", nil
			}))
			requireState(t, s, second.ID, Succeeded)
		})
	}
}

// The reported interleaving: A submits for a cloud name, its identity then moves away, and
// B is allocated the same name. Both would submit against it.
func TestFleetPGLaunchHoldsTheRecordedCloudName(t *testing.T) {
	ctx := t.Context()
	db := launchDB(t).Gorm
	s := New(db)
	a := requested(t, s, request())
	require.ErrorIs(t, s.Dispatch(ctx, "p", a.ID, answer("create-a")), ErrUnknown)
	require.NoError(t, db.Exec("UPDATE cloud_identities SET location = 'moved'").Error)
	in := request()
	in.RequestID, in.ClusterUID = "second", "22222222-2222-4222-8222-222222222222"
	insertIdentity(t, db, in.ClusterUID, in.CloudName, "bbcdefghijklmnopqrstuvwxyz")
	_, err := s.Request(ctx, in)
	require.ErrorIs(t, err, ErrActive)
	// The control: the same identity under its own name is free.
	require.NoError(t, db.Exec("UPDATE cloud_identities SET cloud_name = 'dcf-b' WHERE cluster_uid = ?", in.ClusterUID).Error)
	in.CloudName = "dcf-b"
	_, err = s.Request(ctx, in)
	require.NoError(t, err)
}

// A runner can say DONE, but only the Observer proves it, whichever report comes first.
func TestFleetPGLaunchEvidenceKeepsItsSource(t *testing.T) {
	observed := func(status string) writerslot.CloudOperation { return seen(observer, "create", status, "") }
	reported := func(status string) writerslot.CloudOperation { return seen(runner, "create", status, "") }
	withError := func(op writerslot.CloudOperation, code, message string) writerslot.CloudOperation {
		op.ErrorCode, op.ErrorMessage = code, message
		return op
	}
	for name, tc := range map[string]struct {
		ops  []writerslot.CloudOperation
		want State
	}{
		"observer running, runner done": {[]writerslot.CloudOperation{observed("RUNNING"), reported("DONE")}, Unknown},
		"runner done, observer running": {[]writerslot.CloudOperation{reported("DONE"), observed("RUNNING")}, Unknown},
		"runner done only":              {[]writerslot.CloudOperation{reported("DONE")}, Unknown},
		"runner running, observer done": {[]writerslot.CloudOperation{reported("RUNNING"), observed("DONE")}, Succeeded},
		"observer done, runner running": {[]writerslot.CloudOperation{observed("DONE"), reported("RUNNING")}, Succeeded},
		"runner error, observer done":   {[]writerslot.CloudOperation{withError(reported("DONE"), "13", ""), observed("DONE")}, Unknown},
		"runner message, observer done": {[]writerslot.CloudOperation{withError(reported("DONE"), "", "m"), observed("DONE")}, Unknown},
		"observer message, runner done": {[]writerslot.CloudOperation{withError(observed("DONE"), "", "m"), reported("DONE")}, Unknown},
	} {
		t.Run(name, func(t *testing.T) {
			db := launchDB(t).Gorm
			s, m := New(db), manager(t, db)
			row := requested(t, s, request())
			require.ErrorIs(t, s.Dispatch(t.Context(), "p", row.ID, answer("create")), ErrUnknown)
			tc.ops[0].RunUID = createRun(t, db, row.ID)
			record(t, m, tc.ops...)
			last := tc.ops[len(tc.ops)-1]
			var stored struct{ Status, Source string }
			require.NoError(t, db.Raw("SELECT status, source FROM cloud_operations").Scan(&stored).Error)
			require.Equal(t, last.Status, stored.Status)
			require.Equal(t, last.Source, stored.Source, "the status is labelled with its own source")
			err := s.Reconcile(t.Context(), "p", row.ID)
			if tc.want == Unknown {
				require.ErrorIs(t, err, ErrUnknown)
				force(t, db, row.ID, Succeeded, "create", "missing launch observation")
			} else {
				require.NoError(t, err)
			}
			requireState(t, s, row.ID, tc.want)
		})
	}
}

// force tries to settle the launch in SQL, as a writer that skipped the Go checks would.
func force(t *testing.T, db *gorm.DB, id string, to State, name, refusal string) {
	t.Helper()
	refusedWith(t, db.Exec(`UPDATE provider_cluster_launches SET state = ?, operation_name = ?,
		operation_id = (SELECT id FROM cloud_operations WHERE operation_name = ?) WHERE id = ?`, to, name, name, id).Error, "23001", refusal)
}

// One run can leave two create operations. The failure of one must not settle the launch
// while the other may still be building the cluster.
func TestFleetPGLaunchAmbiguousEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, answered string // the submission's answer, empty when it was lost
		second         func(run string) writerslot.CloudOperation
	}{
		{"answered, second create running", "a", func(run string) writerslot.CloudOperation { return seen(observer, "a", "RUNNING", run) }},
		{"lost, second create running", "", func(run string) writerslot.CloudOperation { return seen(observer, "a", "RUNNING", run) }},
		{"lost, second create unattributed", "", func(string) writerslot.CloudOperation { return seen(observer, "a", "RUNNING", "") }},
		{"lost, second operation untyped", "", func(string) writerslot.CloudOperation {
			op := seen(observer, "a", "RUNNING", "")
			op.Type = ""
			return op
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			db := launchDB(t).Gorm
			s, m := New(db), manager(t, db)
			row := requested(t, s, request())
			submit := answer(tc.answered)
			if tc.answered == "" {
				submit = func(context.Context) (string, error) { return "", errors.New("timeout") }
			}
			require.ErrorIs(t, s.Dispatch(ctx, "p", row.ID, submit), ErrUnknown)
			run := createRun(t, db, row.ID)
			failed := seen(observer, "b", writerslot.OpDone, run)
			failed.ErrorCode = "DENIED"
			record(t, m, failed, tc.second(run))
			require.NoError(t, m.ResolveOperation(ctx, request().ClusterUID, "b", writerslot.ResolutionReconciled))
			require.ErrorIs(t, s.Reconcile(ctx, "p", row.ID), ErrUnknown)
			refusal := "missing launch observation"
			if tc.answered != "" {
				refusal = "launch operation is already bound"
			}
			force(t, db, row.ID, Failed, "b", refusal)
			requireState(t, s, row.ID, Unknown)
		})
	}
}

func TestFleetPGLaunchKeepsTheAnswer(t *testing.T) {
	ctx := t.Context()
	db := launchDB(t).Gorm
	s, m := New(db), manager(t, db)
	row := requested(t, s, request())
	// The caller gives up as the answer arrives. The answer is still recorded.
	gone, cancel := context.WithCancel(ctx)
	require.ErrorIs(t, s.Dispatch(gone, "p", row.ID, func(context.Context) (string, error) {
		cancel()
		return "create", nil
	}), context.Canceled)
	require.Equal(t, "create", *requireState(t, s, row.ID, Unknown).OperationName)
	require.NoError(t, s.bind(ctx, "p", row.ID, "create"))
	require.ErrorIs(t, s.bind(ctx, "p", row.ID, "other"), opjournal.ErrStale)
	// Evidence about another operation never settles it, in Go or in SQL.
	run := createRun(t, db, row.ID)
	record(t, m, seen(observer, "other", writerslot.OpDone, run))
	require.ErrorIs(t, s.Reconcile(ctx, "p", row.ID), ErrUnknown)
	force(t, db, row.ID, Succeeded, "other", "already bound")
}

func TestFleetPGLaunchAnswersDisagree(t *testing.T) {
	ctx := t.Context()
	db := launchDB(t).Gorm
	s, m := New(db), manager(t, db)
	row := requested(t, s, request())
	err := s.Dispatch(ctx, "p", row.ID, func(context.Context) (string, error) {
		record(t, m, seen(observer, "found", writerslot.OpDone, createRun(t, db, row.ID)))
		require.NoError(t, s.Reconcile(ctx, "p", row.ID))
		return "answered", nil
	})
	require.ErrorIs(t, err, ErrUnknown)
	require.ErrorIs(t, err, opjournal.ErrStale)
}

// An operation being recorded while the launch settles is waited for, then counted.
func TestFleetPGLaunchWaitsForAnOperationInFlight(t *testing.T) {
	ctx := t.Context()
	env := launchDB(t)
	db := env.Gorm
	s, m := New(db), manager(t, db)
	row := requested(t, s, request())
	require.ErrorIs(t, s.Dispatch(ctx, "p", row.ID, answer("create")), ErrUnknown)
	run := createRun(t, db, row.ID)
	record(t, m, seen(observer, "create", writerslot.OpDone, run))
	writer := env.ConnectArea(t, "fleet").Begin()
	require.NoError(t, writer.Error)
	defer writer.Rollback()
	require.NoError(t, writer.Exec(`INSERT INTO cloud_operations (cluster_uid, operation_name, operation_type, status, source, first_seen_at, last_seen_at)
		VALUES (?, 'second', 'CREATE_CLUSTER', 'RUNNING', 'RUNNER_LOG', now(), now())`, request().ClusterUID).Error)
	settled := make(chan error, 1)
	go func() { settled <- s.Reconcile(ctx, "p", row.ID) }()
	require.Eventually(t, func() bool {
		var blocked bool
		return writer.Raw("SELECT EXISTS (SELECT FROM pg_locks WHERE NOT granted AND pg_backend_pid() = ANY(pg_blocking_pids(pid)))").
			Scan(&blocked).Error == nil && blocked
	}, 5*time.Second, 5*time.Millisecond)
	require.NoError(t, writer.Commit().Error)
	require.ErrorIs(t, <-settled, ErrUnknown)
}

// The database refuses each forbidden change on its own, for a role that may write every
// row but owns nothing. Every statement is legal but for the one thing it names.
func TestFleetPGLaunchGuardsUnderTheWriterRole(t *testing.T) {
	env := launchDB(t)
	admin := env.Gorm
	role := "launch_writer_" + env.Name
	for _, ddl := range []string{
		"CREATE ROLE " + role + " NOLOGIN",
		"GRANT USAGE ON SCHEMA fleet TO " + role,
		"GRANT SELECT, INSERT, UPDATE, DELETE, TRUNCATE ON ALL TABLES IN SCHEMA fleet TO " + role,
		"GRANT USAGE ON ALL SEQUENCES IN SCHEMA fleet TO " + role,
	} {
		require.NoError(t, admin.Exec(ddl).Error)
	}
	t.Cleanup(func() {
		require.NoError(t, admin.Exec("DROP OWNED BY "+role).Error)
		require.NoError(t, admin.Exec("DROP ROLE "+role).Error)
	})
	db := env.ConnectArea(t, "fleet")
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	require.NoError(t, db.Exec("SET ROLE "+role).Error)

	ctx := t.Context()
	s := New(db)
	id := requested(t, s, request()).ID
	set := func(changes string, args ...any) error {
		return db.Exec("UPDATE provider_cluster_launches SET last_progress_at = clock_timestamp(), "+changes, args...).Error
	}
	for column, value := range map[string]string{
		"request_id": "'other'", "requester_sid": "'other'", "request_digest": "'sha256:" + fmt.Sprintf("%064d", 0) + "'", "project_id": "'other'",
	} {
		refusedWith(t, set("state = 'UNKNOWN', "+column+" = "+value), "23001", "immutable launch request")
	}
	refusedWith(t, set("cloud_name = 'other', state = 'UNKNOWN'"), "23514", "ck_launch_cloud_v1")
	refusedWith(t, set("state = 'UNKNOWN', operation_id = 1"), "23514", "ck_launch_state_v1")
	refusedWith(t, set("state = 'REQUESTED'"), "23001", "illegal launch transition")

	require.ErrorIs(t, s.Dispatch(ctx, "p", id, answer("create")), ErrUnknown)
	refusedWith(t, set("operation_name = 'other'"), "23001", "already bound")
	refusedWith(t, set("operation_name = NULL"), "23001", "already bound")
	refusedWith(t, set("state = 'UNKNOWN'"), "23001", "illegal launch transition")

	m := manager(t, db)
	run := createRun(t, db, id)
	record(t, m, seen(observer, "create", writerslot.OpRunning, run))
	force(t, db, id, Succeeded, "create", "missing launch observation")
	record(t, m, seen(observer, "create", writerslot.OpDone, ""))
	force(t, db, id, Failed, "create", "missing launch observation")
	// Evidence attributed to another request does not count.
	require.NoError(t, db.Exec("UPDATE runs SET request_id = gen_random_uuid()").Error)
	force(t, db, id, Succeeded, "create", "missing launch observation")
	require.NoError(t, db.Exec("UPDATE runs SET request_id = ?", id).Error)
	require.NoError(t, s.Reconcile(ctx, "p", id))

	// Terminal rows do not reopen, and a succeeded one cannot be failed to free its target.
	refusedWith(t, set("state = 'UNKNOWN', operation_id = NULL"), "23001", "illegal launch transition")
	refusedWith(t, set("state = 'FAILED'"), "23001", "illegal launch transition")
	for _, change := range []string{
		"UPDATE provider_cluster_launch_events SET at = now()", "DELETE FROM provider_cluster_launch_events", "TRUNCATE provider_cluster_launch_events",
		"TRUNCATE provider_cluster_launches CASCADE",
	} {
		refusedWith(t, db.Exec(change).Error, "23001", "launch history is immutable")
	}
	// The history, which cannot be deleted, refuses this before the launch's own guard runs.
	refusedWith(t, db.Exec("DELETE FROM provider_cluster_launches").Error, "23503", "fk_launch_event")
	refusedWith(t, db.Exec(`INSERT INTO provider_cluster_launch_events (launch_id, seq, state, at)
		SELECT id, 4, state, last_progress_at FROM provider_cluster_launches`).Error, "23001", "launch history is immutable")
}
