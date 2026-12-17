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
	return writerslot.CloudOperation{Name: name, Type: "CREATE_CLUSTER", Status: status, Source: source, RunUID: run,
		TargetLink: "https://container.googleapis.com/v1/projects/123/locations/us-central1/clusters/" + request().CloudName}
}

// overdue moves the launch past its submission deadline. Nothing but the owner, with the
// guard off, can do that.
func overdue(t *testing.T, db *gorm.DB, id string) {
	t.Helper()
	for _, statement := range []string{
		"ALTER TABLE provider_cluster_launches DISABLE TRIGGER tr_launch_guard",
		"UPDATE provider_cluster_launches SET submission_deadline = clock_timestamp() WHERE id = '" + id + "'",
		"ALTER TABLE provider_cluster_launches ENABLE TRIGGER tr_launch_guard",
	} {
		require.NoError(t, db.Exec(statement).Error)
	}
}

func listed(t *testing.T, m *writerslot.Manager, complete bool) {
	t.Helper()
	require.NoError(t, m.RecordObservation(t.Context(), request().ClusterUID, writerslot.Observation{Complete: complete}))
}

func lost(context.Context) (string, error) { return "", errors.New("timeout") }

var operator = opjournal.Actor{Issuer: "issuer", Subject: "operator", Incarnation: "1", Sid: "session"}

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
	overdue(t, db, id)
	listed(t, m, true)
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

// Once a managed cloud name is allocated, no other identity can have it: not while its
// cluster lives, not after that cluster was destroyed, and not after its identity moved away.
// The launch layer refuses the same name on its own when the allocation guard is off.
func TestFleetPGCloudNameIsNeverReused(t *testing.T) {
	const other = "22222222-2222-4222-8222-222222222222"
	allocate := func(db *gorm.DB, mode string) error {
		nonce, backend := "'bbcdefghijklmnopqrstuvwxyz'", "'pg'"
		if mode != "managed" {
			nonce, backend = "NULL", "NULL"
		}
		return db.Exec(`INSERT INTO cloud_identities (cluster_uid, onboarding_id, management_mode, cloud,
			project_id, location, cloud_name, ownership_nonce, state_backend, state_ref, data_class,
			intent_recorded_at, created_at, updated_at)
			VALUES (?, gen_random_uuid(), ?, 'gke', 'cloud-project', 'us-central1', ?,
			`+nonce+`, `+backend+`, `+backend+`, 'retained', now(), now(), now())`, other, mode, request().CloudName).Error
	}
	for name, tc := range map[string]struct {
		outcome State
		release string
		active  bool // whether the launch layer also holds the name
	}{
		"destroyed after success": {Succeeded, "lifecycle = 'DESTROYED'", true},
		"destroyed after failure": {Failed, "lifecycle = 'DESTROYED'", false},
		"moved during submission": {Unknown, "location = 'moved'", true},
		"moved after failure":     {Failed, "location = 'moved'", false},
		"destroyed, never asked":  {"", "lifecycle = 'DESTROYED'", false},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			db := launchDB(t).Gorm
			s, m := New(db), manager(t, db)
			if tc.outcome != "" {
				row := requested(t, s, request())
				require.ErrorIs(t, s.Dispatch(ctx, "p", row.ID, answer("create")), ErrUnknown)
				op := seen(observer, "create", writerslot.OpDone, createRun(t, db, row.ID))
				switch tc.outcome {
				case Failed:
					op.ErrorCode = "DENIED"
					record(t, m, op)
					require.NoError(t, m.ResolveOperation(ctx, request().ClusterUID, "create", writerslot.ResolutionReconciled))
					require.NoError(t, s.Reconcile(ctx, "p", row.ID))
				case Succeeded:
					record(t, m, op)
					require.NoError(t, s.Reconcile(ctx, "p", row.ID))
				}
				requireState(t, s, row.ID, tc.outcome)
			}
			require.NoError(t, db.Exec("UPDATE cloud_identities SET "+tc.release).Error)
			refusedWith(t, allocate(db, "managed"), "23505", "never allocated twice")

			// Renaming an identity allocates its new name too.
			insertIdentity(t, db, other, "dcf-b", "bbcdefghijklmnopqrstuvwxyz")
			in := request()
			in.RequestID, in.ClusterUID = "second", other
			rename := "UPDATE cloud_identities SET cloud_name = '" + in.CloudName + "' WHERE cluster_uid = '" + other + "'"
			refusedWith(t, db.Exec(rename).Error, "23505", "never allocated twice")
			require.NoError(t, db.Exec("ALTER TABLE cloud_identities DISABLE TRIGGER tr_cloud_identities_name_once").Error)
			require.NoError(t, db.Exec(rename).Error)
			_, err := s.Request(ctx, in)
			if tc.active {
				require.ErrorIs(t, err, ErrActive)
			} else {
				require.NoError(t, err, "only the allocation guard refuses this one")
			}
		})
	}
	t.Run("an observed cluster keeps its owner's name", func(t *testing.T) {
		db := launchDB(t).Gorm
		require.NoError(t, db.Exec("UPDATE cloud_identities SET lifecycle = 'DESTROYED'").Error)
		require.NoError(t, allocate(db, "observe_only"))
	})
}

// A request can lose its target before anything was submitted. It must not hold it forever,
// and nothing that was submitted may be cancelled.
func TestFleetPGLaunchCancel(t *testing.T) {
	ctx := t.Context()
	db := launchDB(t).Gorm
	s := New(db)
	first := requested(t, s, request())
	require.NoError(t, db.Exec("UPDATE cloud_identities SET tombstoned_at = now()").Error)
	require.ErrorIs(t, s.Dispatch(ctx, "p", first.ID, answer("create")), opjournal.ErrStale)
	require.NoError(t, db.Exec("UPDATE cloud_identities SET tombstoned_at = NULL").Error)

	require.ErrorIs(t, s.Cancel(ctx, "p", first.ID, operator, " "), opjournal.ErrInvalid)
	require.ErrorIs(t, s.Cancel(ctx, "p", first.ID, opjournal.Actor{}, "stale"), opjournal.ErrInvalid)
	require.ErrorIs(t, s.Cancel(ctx, "other", first.ID, operator, "stale"), opjournal.ErrNotFound)
	refusedWith(t, db.Exec("UPDATE provider_cluster_launches SET state = 'CANCELLED', last_progress_at = clock_timestamp()").Error,
		"23514", "ck_launch_cancel_v1")
	require.NoError(t, s.Cancel(ctx, "p", first.ID, operator, "stale"))
	var audit struct{ CancelledSubject, CancelReason string }
	require.NoError(t, db.Raw("SELECT cancelled_subject, cancel_reason FROM provider_cluster_launches").Scan(&audit).Error)
	require.Equal(t, "operator", audit.CancelledSubject)
	require.Equal(t, "stale", audit.CancelReason)
	var events []string
	require.NoError(t, db.Raw("SELECT state FROM provider_cluster_launch_events ORDER BY seq").Scan(&events).Error)
	require.Equal(t, []string{"REQUESTED", "CANCELLED"}, events)
	require.ErrorIs(t, s.Cancel(ctx, "p", first.ID, operator, "again"), opjournal.ErrIllegalTransition)
	require.ErrorIs(t, s.Dispatch(ctx, "p", first.ID, answer("create")), opjournal.ErrIllegalTransition)

	// The target is free again, and the cancelled request keeps its own answer.
	require.Equal(t, Cancelled, requested(t, s, request()).State)
	again := request()
	again.RequestID = "second"
	second := requested(t, s, again)
	require.ErrorIs(t, s.Dispatch(ctx, "p", second.ID, func(context.Context) (string, error) {
		require.ErrorIs(t, s.Cancel(ctx, "p", second.ID, operator, "late"), opjournal.ErrIllegalTransition)
		return lost(ctx)
	}), ErrUnknown)
	require.ErrorIs(t, s.Cancel(ctx, "p", second.ID, operator, "late"), opjournal.ErrIllegalTransition)
	refusedWith(t, db.Exec(`UPDATE provider_cluster_launches SET state = 'CANCELLED', submission_deadline = NULL, last_progress_at = clock_timestamp(),
		cancelled_issuer = 'i', cancelled_subject = 's', cancelled_incarnation = '1', cancelled_sid = 's', cancel_reason = 'r'
		WHERE id = ?`, second.ID).Error, "23001", "deadline is immutable")
}

// A runner can say DONE, but only the Observer proves it, whichever report comes first.
func TestFleetPGLaunchEvidenceKeepsItsSource(t *testing.T) {
	observed := func(status string) writerslot.CloudOperation { return seen(observer, "create", status, "") }
	reported := func(status string) writerslot.CloudOperation { return seen(runner, "create", status, "") }
	withError := func(op writerslot.CloudOperation, code, message string) writerslot.CloudOperation {
		op.ErrorCode, op.ErrorMessage = code, message
		return op
	}
	typed := func(op writerslot.CloudOperation, kind string) writerslot.CloudOperation {
		op.Type = kind
		return op
	}
	const elsewhere = "https://container.googleapis.com/v1/projects/123/locations/us-central1/clusters/other"
	targeted := func(op writerslot.CloudOperation, link string) writerslot.CloudOperation {
		op.TargetLink = link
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
		// The Observer and the runner must also describe the same operation.
		"runner create, observer delete": {[]writerslot.CloudOperation{reported("RUNNING"), typed(observed("DONE"), "DELETE_CLUSTER")}, Unknown},
		"runner delete, observer create": {[]writerslot.CloudOperation{typed(reported("RUNNING"), "DELETE_CLUSTER"), observed("DONE")}, Unknown},
		"observer create, runner delete": {[]writerslot.CloudOperation{observed("DONE"), typed(reported("RUNNING"), "DELETE_CLUSTER")}, Unknown},
		"observer gave no type":          {[]writerslot.CloudOperation{reported("RUNNING"), typed(observed("DONE"), "")}, Unknown},
		"runner gave no type":            {[]writerslot.CloudOperation{typed(reported("RUNNING"), ""), observed("DONE")}, Succeeded},
		"observer names another cluster": {[]writerslot.CloudOperation{targeted(reported("RUNNING"), ""), targeted(observed("DONE"), elsewhere)}, Unknown},
		"the targets disagree":           {[]writerslot.CloudOperation{targeted(reported("RUNNING"), elsewhere), observed("DONE")}, Unknown},
		"observer gave no target":        {[]writerslot.CloudOperation{reported("RUNNING"), targeted(observed("DONE"), "")}, Unknown},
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
	// Two reports that name different runs attribute the operation to neither.
	db := launchDB(t).Gorm
	s, m := New(db), manager(t, db)
	row := requested(t, s, request())
	require.ErrorIs(t, s.Dispatch(t.Context(), "p", row.ID, answer("create")), ErrUnknown)
	record(t, m, seen(runner, "create", "RUNNING", createRun(t, db, row.ID)),
		seen(observer, "create", "DONE", createRun(t, db, "33333333-3333-4333-8333-333333333333")))
	require.ErrorIs(t, s.Reconcile(t.Context(), "p", row.ID), ErrUnknown)
	requireState(t, s, row.ID, Unknown)
}

// force tries to settle the launch in SQL, as a writer that skipped the Go checks would.
func force(t *testing.T, db *gorm.DB, id string, to State, name, refusal string) {
	t.Helper()
	refusedWith(t, db.Exec(`UPDATE provider_cluster_launches SET state = ?, operation_name = ?, operation_source = COALESCE(operation_source, 'ATTRIBUTED'),
		operation_id = (SELECT operation_id FROM provider_cluster_launch_evidence WHERE operation_name = ? AND launch_id = ?) WHERE id = ?`, to, name, name, id, id).Error, "23001", refusal)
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
		// The Observer then calls it a create, below.
		{"lost, second operation disputed", "", func(string) writerslot.CloudOperation {
			op := seen(runner, "a", "RUNNING", "")
			op.Type = "DELETE_CLUSTER"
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
				submit = lost
			}
			require.ErrorIs(t, s.Dispatch(ctx, "p", row.ID, submit), ErrUnknown)
			run := createRun(t, db, row.ID)
			failed := seen(observer, "b", writerslot.OpDone, run)
			failed.ErrorCode = "DENIED"
			second := tc.second(run)
			record(t, m, failed, second)
			if second.Type == "DELETE_CLUSTER" {
				record(t, m, seen(observer, "a", "RUNNING", ""))
			}
			require.NoError(t, m.ResolveOperation(ctx, request().ClusterUID, "b", writerslot.ResolutionReconciled))
			overdue(t, db, row.ID)
			listed(t, m, true)
			require.ErrorIs(t, s.Reconcile(ctx, "p", row.ID), ErrUnknown)
			if tc.answered != "" {
				force(t, db, row.ID, Failed, "b", "launch operation is already bound")
			} else {
				force(t, db, row.ID, Failed, "b", "illegal launch transition")
				refusedWith(t, attributeTo(db, row.ID, "b"), "23001", "missing launch observation")
			}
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

// attributeTo binds a lost launch in SQL, as a writer that skipped the Go checks would.
func attributeTo(db *gorm.DB, id, name string) error {
	return db.Exec(`UPDATE provider_cluster_launches SET operation_name = ?, operation_source = 'ATTRIBUTED' WHERE id = ?`, name, id).Error
}

// The reported sequence: A is being submitted while the Observer records B, a create of the
// same cluster that failed. B is not A's answer. Settling on it would give the target to a
// second launch while A is still running.
func TestFleetPGLaunchIsNotSettledDuringSubmission(t *testing.T) {
	for _, answered := range []bool{true, false} {
		t.Run(fmt.Sprintf("answered=%t", answered), func(t *testing.T) {
			ctx := t.Context()
			db := launchDB(t).Gorm
			s, m := New(db), manager(t, db)
			row := requested(t, s, request())
			again := request()
			again.RequestID = "second"
			held := func() {
				t.Helper()
				require.ErrorIs(t, s.Reconcile(ctx, "p", row.ID), ErrUnknown)
				require.Nil(t, requireState(t, s, row.ID, Unknown).OperationID)
				_, err := s.Request(ctx, again)
				require.ErrorIs(t, err, ErrActive)
			}
			run := ""
			err := s.Dispatch(ctx, "p", row.ID, func(context.Context) (string, error) {
				run = createRun(t, db, row.ID)
				b := seen(observer, "b", writerslot.OpDone, run)
				b.ErrorCode = "DENIED"
				record(t, m, b)
				require.NoError(t, m.ResolveOperation(ctx, request().ClusterUID, "b", writerslot.ResolutionReconciled))
				listed(t, m, true)
				held()
				require.Nil(t, requireState(t, s, row.ID, Unknown).OperationName)
				refusedWith(t, attributeTo(db, row.ID, "b"), "23001", "missing launch observation")
				force(t, db, row.ID, Failed, "b", "illegal launch transition")
				if !answered {
					return lost(ctx)
				}
				return "a", nil
			})
			require.ErrorIs(t, err, ErrUnknown)
			held()
			if answered {
				require.Equal(t, "a", *requireState(t, s, row.ID, Unknown).OperationName)
				return
			}
			// The answer is lost. A listing that began before the deadline, or that is
			// incomplete, still proves nothing about A.
			overdue(t, db, row.ID)
			held()
			listed(t, m, false)
			held()
			// A complete one shows A too, and then two operations compete.
			record(t, m, seen(observer, "a", writerslot.OpRunning, run))
			listed(t, m, true)
			held()
			require.Nil(t, requireState(t, s, row.ID, Unknown).OperationName)
		})
	}
}

// Attribution is durable before the outcome: a launch whose operation is still running is
// bound to it, and a later answer that disagrees is reported, never merged.
func TestFleetPGLaunchAttributesALostAnswer(t *testing.T) {
	ctx := t.Context()
	db := launchDB(t).Gorm
	s, m := New(db), manager(t, db)
	row := requested(t, s, request())
	require.ErrorIs(t, s.Dispatch(ctx, "p", row.ID, lost), ErrUnknown)
	record(t, m, seen(observer, "create", writerslot.OpRunning, createRun(t, db, row.ID)))
	overdue(t, db, row.ID)
	listed(t, m, true)
	require.ErrorIs(t, s.Reconcile(ctx, "p", row.ID), ErrUnknown)
	require.Equal(t, "create", *requireState(t, s, row.ID, Unknown).OperationName)
	require.ErrorIs(t, s.bind(ctx, "p", row.ID, "other"), opjournal.ErrStale)
	record(t, m, seen(observer, "create", writerslot.OpDone, ""))
	require.NoError(t, s.Reconcile(ctx, "p", row.ID))
	requireState(t, s, row.ID, Succeeded)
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

// asRole returns a connection that holds only the given grants.
func asRole(t *testing.T, env *pgtest.Env, name string, grants func(string) []string) *gorm.DB {
	t.Helper()
	role := name + "_" + env.Name
	for _, ddl := range append([]string{"CREATE ROLE " + role + " NOLOGIN", "GRANT USAGE ON SCHEMA fleet TO " + role}, grants(role)...) {
		require.NoError(t, env.Gorm.Exec(ddl).Error)
	}
	t.Cleanup(func() {
		require.NoError(t, env.Gorm.Exec("DROP OWNED BY "+role).Error)
		require.NoError(t, env.Gorm.Exec("DROP ROLE "+role).Error)
	})
	db := env.ConnectArea(t, "fleet")
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	require.NoError(t, db.Exec("SET ROLE "+role).Error)
	return db
}

// The journal's role runs a whole launch, and the evidence role records what settles it.
// Neither can do the other's part, and neither can rewrite a run's or an operation's
// attribution. Every refused statement is legal but for the one thing it names.
func TestFleetPGLaunchGuardsUnderSeparateRoles(t *testing.T) {
	env := launchDB(t)
	db := asRole(t, env, "launch_journal", schema.LaunchJournalGrants)
	evidence := asRole(t, env, "launch_evidence", schema.LaunchEvidenceGrants)

	ctx := t.Context()
	s := New(db)
	id := requested(t, s, request()).ID
	set := func(changes string, args ...any) error {
		return db.Exec("UPDATE provider_cluster_launches SET last_progress_at = clock_timestamp(), "+changes, args...).Error
	}
	// The owner holds every right, so only the guard refuses these.
	for column, value := range map[string]string{
		"request_id": "'other'", "requester_sid": "'other'", "request_digest": "'sha256:" + fmt.Sprintf("%064d", 0) + "'", "project_id": "'other'",
	} {
		change := "UPDATE provider_cluster_launches SET submission_deadline = now(), state = 'UNKNOWN', " + column + " = " + value
		refusedWith(t, env.Gorm.Exec(change).Error, "23001", "immutable launch request")
		refusedWith(t, db.Exec(change).Error, "42501", "permission denied")
	}
	const begin = "state = 'UNKNOWN', submission_deadline = now()"
	refusedWith(t, env.Gorm.Exec("UPDATE provider_cluster_launches SET cloud_name = 'other', "+begin).Error, "23514", "ck_launch_cloud_v1")
	refusedWith(t, set(begin+", operation_id = 1"), "23514", "ck_launch_state_v1")
	refusedWith(t, set("state = 'UNKNOWN'"), "23514", "ck_launch_state_v1")
	refusedWith(t, set("state = 'REQUESTED'"), "23001", "illegal launch transition")

	require.ErrorIs(t, s.Dispatch(ctx, "p", id, answer("create")), ErrUnknown)
	refusedWith(t, set("submission_deadline = now()"), "23001", "deadline is immutable")
	refusedWith(t, set("operation_name = 'other'"), "23001", "already bound")
	refusedWith(t, set("operation_source = 'ATTRIBUTED'"), "23001", "already bound")
	refusedWith(t, set("operation_name = NULL, operation_source = NULL"), "23001", "already bound")
	refusedWith(t, set("state = 'UNKNOWN'"), "23001", "illegal launch transition")

	m := manager(t, evidence)
	run := createRun(t, evidence, id)
	record(t, m, seen(observer, "create", writerslot.OpRunning, run))
	force(t, db, id, Succeeded, "create", "missing launch observation")

	// The journal cannot make its own evidence.
	for _, change := range []string{
		"UPDATE cloud_operations SET observer_status = 'DONE'", "UPDATE cloud_operations SET conflicted = false",
		"UPDATE cloud_operations SET resolution = 'RECONCILED'", "DELETE FROM cloud_operations",
		"UPDATE runs SET request_id = '" + id + "'", "UPDATE cluster_observations SET observer_listed_at = now()",
		"UPDATE cloud_identities SET updated_at = now()",
		"INSERT INTO provider_cluster_launch_events (launch_id, seq, state, at) VALUES ('" + id + "', 3, 'SUCCEEDED', now())",
		"DELETE FROM provider_cluster_launches",
	} {
		refusedWith(t, db.Exec(change).Error, "42501", "permission denied")
	}
	// The evidence role cannot settle, and cannot move evidence to another launch or run.
	refusedWith(t, evidence.Exec("UPDATE provider_cluster_launches SET state = 'FAILED'").Error, "42501", "permission denied")
	for _, change := range []string{
		"UPDATE runs SET request_id = gen_random_uuid()", "UPDATE runs SET kind = 'DESTROY'", "UPDATE runs SET actor_id = 'other'",
		"UPDATE cloud_operations SET run_id = NULL", "UPDATE cloud_operations SET operation_name = 'other'",
		"UPDATE cloud_operations SET operation_type = 'OTHER'", "UPDATE cloud_operations SET observer_type = 'OTHER'",
		"UPDATE cloud_operations SET target_link = 'other'", "UPDATE cloud_operations SET observer_target = 'other'",
		"UPDATE cloud_operations SET observer_run_id = NULL",
	} {
		refusedWith(t, evidence.Exec(change).Error, "23001", "is evidence and cannot change")
	}
	record(t, m, seen(observer, "create", writerslot.OpDone, ""))
	force(t, db, id, Failed, "create", "missing launch observation")
	require.NoError(t, s.Reconcile(ctx, "p", id))

	// Terminal rows do not reopen, and a succeeded one cannot be failed to free its target.
	refusedWith(t, set("state = 'UNKNOWN', operation_id = NULL"), "23001", "illegal launch transition")
	refusedWith(t, set("state = 'FAILED'"), "23001", "illegal launch transition")
	for _, change := range []string{
		"UPDATE provider_cluster_launch_events SET at = now()", "DELETE FROM provider_cluster_launch_events", "TRUNCATE provider_cluster_launch_events",
		"TRUNCATE provider_cluster_launches CASCADE",
	} {
		refusedWith(t, env.Gorm.Exec(change).Error, "23001", "launch history is immutable")
	}
	// The history, which cannot be deleted, refuses this before the launch's own guard runs.
	refusedWith(t, env.Gorm.Exec("DELETE FROM provider_cluster_launches").Error, "23503", "fk_launch_event")
	refusedWith(t, env.Gorm.Exec(`INSERT INTO provider_cluster_launch_events (launch_id, seq, state, at)
		SELECT id, 4, state, last_progress_at FROM provider_cluster_launches`).Error, "23001", "launch history is immutable")
	// A conflict, once seen, stays.
	conflicting := seen(runner, "create", writerslot.OpDone, "")
	conflicting.Type = "DELETE_CLUSTER"
	record(t, m, conflicting)
	refusedWith(t, evidence.Exec("UPDATE cloud_operations SET conflicted = false").Error, "23001", "is evidence and cannot change")
}
