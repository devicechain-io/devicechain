// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package opjournal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/devicechain-io/dc-fleet/internal/pgtest"
	"github.com/devicechain-io/dc-fleet/schema"
	"github.com/devicechain-io/dc-microservice/ledger"
)

var (
	ada = Actor{Issuer: "https://id.example", Subject: "ada", Incarnation: "inc-1", Sid: "sid-1"}
	bob = Actor{Issuer: "https://id.example", Subject: "bob", Incarnation: "inc-7", Sid: "sid-9"}
)

// journal returns a migrated fleet schema holding project-a (instances i1, i2, and i-gone, which
// is being deleted) and project-b (instance j1), and its environment for extra connections.
func journal(t *testing.T) (*pgtest.Env, *gorm.DB) {
	t.Helper()
	env := pgtest.OpenArea(t, "fleet")
	db := env.Gorm
	require.NoError(t, gormigrate.New(db, gormigrate.DefaultOptions, schema.Migrations).Migrate())
	for _, sql := range []string{
		`INSERT INTO provider_projects (id) VALUES ('project-a'), ('project-b')`,
		`INSERT INTO provider_clusters (id, project_id, registered_enrollment_uid) VALUES ('c1', 'project-a', 'e1'), ('c2', 'project-b', 'e2')`,
		`INSERT INTO provider_instances (id, project_id, cluster_id, enrollment_uid, instance_name, deleting) VALUES
			('i1', 'project-a', 'c1', 'e1', 'one', false), ('i2', 'project-a', 'c1', 'e1', 'two', false),
			('i-gone', 'project-a', 'c1', 'e1', 'gone', true), ('j1', 'project-b', 'c2', 'e2', 'other', false)`,
	} {
		require.NoError(t, db.Exec(sql).Error, sql)
	}
	return env, db
}

var requestSeq atomic.Int64

// request is a new request with a request id of its own.
func request(instance string) NewOperation {
	return NewOperation{Project: "project-a", Instance: instance, Action: "Upgrade",
		Request: json.RawMessage(`{"release":"1.17.0", "areas":["b","a"], "budget": 1.50}`), Requester: ada,
		RequestID: fmt.Sprintf("req-%d", requestSeq.Add(1))}
}

func move(op Operation, from, to State, actor Actor) Change {
	return Change{Project: op.Project, Operation: op.ID, From: from, To: to, Actor: actor, RequestID: "req-2"}
}

// dispatched writes the dispatch record an operation needs before it may enter DISPATCHED (the
// commit point writes the real one).
func dispatched(t *testing.T, db *gorm.DB, operation string) {
	t.Helper()
	digest := "sha256:" + string(make64('0'))
	require.NoError(t, db.Exec(`INSERT INTO provider_instance_operation_dispatches (operation_id, terms_digest, record,
		record_digest, dispatched_at) VALUES (?, ?, '{}', ?, now())`, operation, digest, digest).Error)
}

func events(t *testing.T, s *Store, instance string) []Event {
	t.Helper()
	ev, err := s.Events(context.Background(), "project-a", instance, 0, 1000)
	require.NoError(t, err)
	return ev
}

func TestFleetPGJournalLifecycle(t *testing.T) {
	_, db := journal(t)
	s := New(db)
	ctx := context.Background()

	op, err := s.Request(ctx, request("i1"))
	require.NoError(t, err)
	const canonical = `{"areas":["b","a"],"budget":1.5,"release":"1.17.0"}`
	want, err := ledger.Digest(json.RawMessage(canonical))
	require.NoError(t, err)
	require.Equal(t, want, op.RequestDigest)
	require.Equal(t, canonical, string(op.Request))
	require.Equal(t, "c1", op.Cluster)

	got, err := s.Get(ctx, "project-a", op.ID)
	require.NoError(t, err)
	require.Equal(t, StateRequested, got.State)
	require.Equal(t, ada, got.Requester)
	require.Equal(t, want, got.RequestDigest)
	// The stored bytes are the canonical bytes: reading back does not re-render them.
	require.Equal(t, canonical, string(got.Request))
	_, err = s.Get(ctx, "project-b", op.ID)
	require.ErrorIs(t, err, ErrNotFound)

	deadline := time.Date(2026, 12, 10, 8, 0, 0, 0, time.FixedZone("EST", -5*3600))
	c := move(op, StateRequested, StateApproved, bob)
	c.ExpiresAt, c.Reason, c.Detail = &deadline, "approved", json.RawMessage(`{"envelope":"env-1"}`)
	op, err = s.Transition(ctx, c)
	require.NoError(t, err)
	require.Equal(t, StateApproved, op.State)
	require.True(t, op.ExpiresAt.Equal(deadline))
	require.Equal(t, time.UTC, op.ExpiresAt.Location())
	dispatched(t, db, op.ID)
	_, err = s.Transition(ctx, move(op, StateApproved, StateDispatched, Actor{}))
	require.NoError(t, err)
	op, err = s.Transition(ctx, move(op, StateDispatched, StateSucceeded, Actor{}))
	require.NoError(t, err)
	got, err = s.Get(ctx, "project-a", op.ID)
	require.NoError(t, err)
	require.Equal(t, StateSucceeded, got.State)
	require.Nil(t, got.ExpiresAt)

	ev := events(t, s, "i1")
	require.Len(t, ev, 4)
	for i, typ := range []State{StateRequested, StateApproved, StateDispatched, StateSucceeded} {
		require.Equal(t, int64(i+1), ev[i].Seq)
		require.Equal(t, typ, ev[i].Type)
		require.Equal(t, op.ID, ev[i].Operation)
	}
	require.Equal(t, ada, ev[0].Actor)
	require.Equal(t, bob, ev[1].Actor)
	require.Equal(t, Actor{}, ev[2].Actor)
	require.JSONEq(t, `{"envelope":"env-1"}`, string(ev[1].Detail))
	require.JSONEq(t, `{}`, string(ev[0].Detail))
	after, err := s.Events(ctx, "project-a", "i1", 2, 1)
	require.NoError(t, err)
	require.Len(t, after, 1)
	require.Equal(t, int64(3), after[0].Seq)
	other, err := s.Events(ctx, "project-b", "i1", 0, 10)
	require.NoError(t, err)
	require.Empty(t, other)

	// A terminal operation frees the slot; the next one continues the instance's sequence.
	next, err := s.Request(ctx, request("i1"))
	require.NoError(t, err)
	_, err = s.Transition(ctx, move(next, StateRequested, StateCancelled, ada))
	require.NoError(t, err)
	ev = events(t, s, "i1")
	require.Len(t, ev, 6)
	require.Equal(t, int64(6), ev[5].Seq)
	require.Equal(t, StateCancelled, ev[5].Type)
}

func TestFleetPGJournalOneActivePerInstance(t *testing.T) {
	env, db := journal(t)
	ctx := context.Background()

	const racers = 8
	var wg sync.WaitGroup
	results := make([]error, racers)
	stores := make([]*Store, racers)
	for i := range stores {
		stores[i] = New(env.ConnectArea(t, "fleet"))
		require.NoError(t, stores[i].db.Exec(`SELECT 1`).Error) // connected before the start
	}
	start := make(chan struct{})
	for i := range racers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, results[i] = stores[i].Request(ctx, request("i1"))
		}()
	}
	close(start)
	wg.Wait()
	admitted := 0
	for _, err := range results {
		if err == nil {
			admitted++
			continue
		}
		require.ErrorIs(t, err, ErrActiveOperation)
	}
	require.Equal(t, 1, admitted)
	require.Len(t, events(t, New(db), "i1"), 1)

	// Another instance is independent.
	_, err := New(db).Request(ctx, request("i2"))
	require.NoError(t, err)

	// Every active state holds the slot.
	s := New(db)
	_, err = s.Request(ctx, request("i1"))
	require.ErrorIs(t, err, ErrActiveOperation)
	var active Operation
	require.NoError(t, db.Raw(`SELECT id FROM provider_instance_operations WHERE instance_id = 'i1'`).Scan(&active.ID).Error)
	active.Project = "project-a"
	for _, step := range [][2]State{{StateRequested, StateApproved}, {StateApproved, StateDispatched}} {
		if step[1] == StateDispatched {
			dispatched(t, db, active.ID)
		}
		_, err = s.Transition(ctx, move(active, step[0], step[1], Actor{}))
		require.NoError(t, err)
		_, err = s.Request(ctx, request("i1"))
		require.ErrorIs(t, err, ErrActiveOperation, "while %s", step[1])
	}

	// Negative control: without the index the store itself would journal a second active
	// operation, so the index is what holds the rule.
	require.NoError(t, db.Exec(`DROP INDEX uix_provider_instance_operations_one_active`).Error)
	_, err = s.Request(ctx, request("i1"))
	require.NoError(t, err)
}

func TestFleetPGJournalRefusals(t *testing.T) {
	_, db := journal(t)
	s := New(db)
	ctx := context.Background()

	for name, tc := range map[string]struct {
		edit func(*NewOperation)
		want error
	}{
		"unknown instance":      {func(r *NewOperation) { r.Instance = "nope" }, ErrNotFound},
		"another project's":     {func(r *NewOperation) { r.Instance = "j1" }, ErrNotFound},
		"being deleted":         {func(r *NewOperation) { r.Instance = "i-gone" }, ErrInstanceDeleting},
		"unknown action":        {func(r *NewOperation) { r.Action = "Scale" }, ErrInvalid},
		"no project":            {func(r *NewOperation) { r.Project = "" }, ErrInvalid},
		"no instance":           {func(r *NewOperation) { r.Instance = "" }, ErrInvalid},
		"no request id":         {func(r *NewOperation) { r.RequestID = "" }, ErrInvalid},
		"system requester":      {func(r *NewOperation) { r.Requester = Actor{} }, ErrInvalid},
		"requester without sid": {func(r *NewOperation) { r.Requester.Sid = "" }, ErrInvalid},
		"requester without inc": {func(r *NewOperation) { r.Requester.Incarnation = "" }, ErrInvalid},
		"array request":         {func(r *NewOperation) { r.Request = json.RawMessage(`[1]`) }, ErrInvalid},
		"null request":          {func(r *NewOperation) { r.Request = json.RawMessage(`null`) }, ErrInvalid},
		"no request":            {func(r *NewOperation) { r.Request = nil }, ErrInvalid},
		"array detail":          {func(r *NewOperation) { r.Detail = json.RawMessage(`[]`) }, ErrInvalid},
		"null detail":           {func(r *NewOperation) { r.Detail = json.RawMessage(`null`) }, ErrInvalid},
	} {
		r := request("i1")
		tc.edit(&r)
		_, err := s.Request(ctx, r)
		require.ErrorIs(t, err, tc.want, name)
	}
	var n int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM provider_instance_operations`).Scan(&n).Error)
	require.Zero(t, n)

	op, err := s.Request(ctx, request("i1"))
	require.NoError(t, err)
	for name, tc := range map[string]struct {
		c    Change
		want error
	}{
		"skip approval":      {move(op, StateRequested, StateDispatched, Actor{}), ErrIllegalTransition},
		"requested succeeds": {move(op, StateRequested, StateSucceeded, Actor{}), ErrIllegalTransition},
		"stay":               {move(op, StateRequested, StateRequested, Actor{}), ErrIllegalTransition},
		"stale from":         {move(op, StateApproved, StateDispatched, Actor{}), ErrStale},
		"partial actor":      {move(op, StateRequested, StateApproved, Actor{Subject: "bob"}), ErrInvalid},
		"other project":      {func() Change { c := move(op, StateRequested, StateApproved, bob); c.Project = "project-b"; return c }(), ErrNotFound},
		"unknown operation":  {func() Change { c := move(op, StateRequested, StateApproved, bob); c.Operation = "nope"; return c }(), ErrNotFound},
		"no project":         {func() Change { c := move(op, StateRequested, StateApproved, bob); c.Project = ""; return c }(), ErrInvalid},
		"null detail": {func() Change {
			c := move(op, StateRequested, StateApproved, bob)
			c.Detail = json.RawMessage(`null`)
			return c
		}(), ErrInvalid},
		"array detail": {func() Change {
			c := move(op, StateRequested, StateApproved, bob)
			c.Detail = json.RawMessage(`[]`)
			return c
		}(), ErrInvalid},
	} {
		_, err := s.Transition(ctx, tc.c)
		require.ErrorIs(t, err, tc.want, name)
	}
	op2, err := s.Request(ctx, request("i2"))
	require.NoError(t, err)
	_, err = s.Transition(ctx, move(op2, StateRequested, StateApproved, bob))
	require.NoError(t, err)
	for _, to := range []State{StateSucceeded, StateFailed, StateRefused, StateRequested} {
		_, err = s.Transition(ctx, move(op2, StateApproved, to, bob))
		require.ErrorIs(t, err, ErrIllegalTransition, "APPROVED to %s", to)
	}
	_, err = s.Transition(ctx, move(op, StateRequested, StateRefused, bob))
	require.NoError(t, err)
	for _, to := range []State{StateRequested, StateApproved, StateCancelled, StateRefused} {
		_, err = s.Transition(ctx, move(op, StateRefused, to, bob))
		require.ErrorIs(t, err, ErrIllegalTransition, "out of REFUSED to %s", to)
	}
	require.Len(t, events(t, s, "i1"), 2)

	// An operation on an instance that has since started deleting can still settle.
	require.NoError(t, db.Exec(`INSERT INTO provider_instances (id, project_id, cluster_id, enrollment_uid, instance_name)
		VALUES ('i3', 'project-a', 'c1', 'e1', 'three')`).Error)
	late, err := s.Request(ctx, request("i3"))
	require.NoError(t, err)
	require.NoError(t, db.Exec(`UPDATE provider_instances SET deleting = true WHERE id = 'i3'`).Error)
	_, err = s.Transition(ctx, move(late, StateRequested, StateCancelled, Actor{}))
	require.NoError(t, err)

	_, err = s.Events(ctx, "project-a", "i1", 0, 0)
	require.ErrorIs(t, err, ErrInvalid)
	_, err = s.Events(ctx, "project-a", "i1", 0, 1001)
	require.ErrorIs(t, err, ErrInvalid)
}

// refused asserts the database refuses a statement and names why.
func refused(t *testing.T, db *gorm.DB, want, sql string) {
	t.Helper()
	err := db.Exec(sql).Error
	require.Error(t, err, sql)
	require.Contains(t, err.Error(), want, sql)
}

func TestFleetPGJournalDatabaseGuards(t *testing.T) {
	_, db := journal(t)
	s := New(db)
	ctx := context.Background()
	op, err := s.Request(ctx, request("i1"))
	require.NoError(t, err)
	id := "'" + op.ID + "'"

	for column, value := range map[string]string{
		"request": `'{"release":"9"}'`, "request_digest": `'sha256:` + string(make64('0')) + `'`, "action": `'Teardown'`,
		"instance_id": `'i2'`, "requester_subject": `'eve'`, "requester_incarnation": `'inc-2'`, "requester_sid": `'sid-2'`,
		"requester_issuer": `'https://other'`, "request_id": `'req-9'`, "created_at": `created_at + interval '1 second'`, "project_id": `'project-b'`,
		"cluster_id": `'c2'`, "id": `'other'`,
	} {
		refused(t, db, "immutable", `UPDATE provider_instance_operations SET `+column+` = `+value+` WHERE id = `+id)
	}
	refused(t, db, "not permitted", `DELETE FROM provider_instance_operations WHERE id = `+id)
	refused(t, db, "not permitted", `TRUNCATE provider_instance_operations CASCADE`)
	refused(t, db, "illegal", `UPDATE provider_instance_operations SET state = 'PAUSED' WHERE id = `+id)

	refused(t, db, "not permitted", `UPDATE provider_instance_operation_events SET type = 'APPROVED'`)
	refused(t, db, "not permitted", `DELETE FROM provider_instance_operation_events`)
	refused(t, db, "not permitted", `TRUNCATE provider_instance_operation_events`)
	refused(t, db, "does not follow", `INSERT INTO provider_instance_operation_events (instance_id, seq, operation_id, type, at)
		VALUES ('i1', 3, `+id+`, 'APPROVED', now())`)
	refused(t, db, "does not follow", `INSERT INTO provider_instance_operation_events (instance_id, seq, operation_id, type, at)
		VALUES ('i1', 1, `+id+`, 'APPROVED', now())`)
	refused(t, db, "ck_provider_instance_operation_events_actor_v1", `INSERT INTO provider_instance_operation_events
		(instance_id, seq, operation_id, type, actor_subject, at) VALUES ('i1', 2, `+id+`, 'REQUESTED', 'bob',
		(SELECT last_progress_at FROM provider_instance_operations WHERE id = `+id+`))`)
	// An event must name an operation of its own instance.
	refused(t, db, "does not match", `INSERT INTO provider_instance_operation_events
		(instance_id, seq, operation_id, type, at) VALUES ('i2', 1, `+id+`, 'APPROVED', now())`)
	// An operation's project and cluster are its instance's.
	refused(t, db, "fk_provider_instance_operations_instance", `INSERT INTO provider_instance_operations (id, project_id,
		cluster_id, instance_id, action, request, request_digest, state, requester_issuer, requester_subject,
		requester_incarnation, requester_sid, request_id, created_at, last_progress_at)
		VALUES ('x', 'project-b', 'c1', 'i2', 'Upgrade', '{}', 'sha256:`+string(make64('a'))+`', 'REQUESTED', 'i', 's', 'n', 'd', 'r', now(), now())`)

	// The guarded columns stay writable where the store writes them, and a terminal row is frozen.
	_, err = s.Transition(ctx, move(op, StateRequested, StateCancelled, ada))
	require.NoError(t, err)
	refused(t, db, "terminal", `UPDATE provider_instance_operations SET state_reason = 'x' WHERE id = `+id)
	refused(t, db, "terminal", `UPDATE provider_instance_operations SET state = 'REQUESTED' WHERE id = `+id)
}

func make64(c byte) []byte {
	b := make([]byte, 64)
	for i := range b {
		b[i] = c
	}
	return b
}

// A failed append rolls back the change it records.
func TestFleetPGJournalAppendFailureRollsBack(t *testing.T) {
	_, db := journal(t)
	s := New(db)
	ctx := context.Background()
	op, err := s.Request(ctx, request("i1"))
	require.NoError(t, err)

	require.NoError(t, db.Exec(`CREATE FUNCTION planted_append_failure() RETURNS trigger LANGUAGE plpgsql AS $fn$
		BEGIN RAISE EXCEPTION 'planted append failure'; END $fn$`).Error)
	require.NoError(t, db.Exec(`CREATE TRIGGER planted_append_failure BEFORE INSERT ON provider_instance_operation_events
		FOR EACH ROW EXECUTE FUNCTION planted_append_failure()`).Error)

	_, err = s.Transition(ctx, move(op, StateRequested, StateApproved, bob))
	require.ErrorContains(t, err, "planted append failure")
	got, err := s.Get(ctx, "project-a", op.ID)
	require.NoError(t, err)
	require.Equal(t, StateRequested, got.State)
	require.True(t, got.LastProgressAt.Equal(op.LastProgressAt))

	_, err = s.Request(ctx, request("i2"))
	require.ErrorContains(t, err, "planted append failure")
	var n int64
	require.NoError(t, db.Raw(`SELECT count(*) FROM provider_instance_operations WHERE instance_id = 'i2'`).Scan(&n).Error)
	require.Zero(t, n)

	// Control: with the planted failure gone, the same change goes through.
	require.NoError(t, db.Exec(`DROP TRIGGER planted_append_failure ON provider_instance_operation_events`).Error)
	_, err = s.Transition(ctx, move(op, StateRequested, StateApproved, bob))
	require.NoError(t, err)
	require.Len(t, events(t, s, "i1"), 2)
}

// The store takes the instance before the operation. A holder that follows the same order
// (instance, then operation) serializes with it; the inverted order deadlocks against that holder.
func TestFleetPGJournalLockOrder(t *testing.T) {
	env, db := journal(t)
	ctx := context.Background()
	op, err := New(db).Request(ctx, request("i1"))
	require.NoError(t, err)

	// holdInOrder locks the instance, waits until another session is blocked on a lock, then
	// locks the operation and commits. It runs on its own goroutine, so it reports, never fails.
	holdInOrder := func(holder, watch *gorm.DB) error {
		return holder.Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec(`SET LOCAL deadlock_timeout = '200ms'`).Error; err != nil {
				return err
			}
			if err := tx.Exec(`SELECT 1 FROM provider_instances WHERE id = 'i1' FOR UPDATE`).Error; err != nil {
				return err
			}
			if err := poll(watch, lockWaiterProbe); err != nil {
				return err
			}
			return tx.Exec(`SELECT 1 FROM provider_instance_operations WHERE id = ? FOR UPDATE`, op.ID).Error
		})
	}

	t.Run("store", func(t *testing.T) {
		s := New(env.ConnectArea(t, "fleet"))
		holder := env.ConnectArea(t, "fleet")
		var holderErr error
		done := make(chan struct{})
		go func() { defer close(done); holderErr = holdInOrder(holder, db) }()
		waitForRowLock(t, db)
		_, err := s.Transition(ctx, move(op, StateRequested, StateApproved, bob))
		<-done
		require.NoError(t, holderErr)
		require.NoError(t, err)
	})

	t.Run("inverted order deadlocks (control)", func(t *testing.T) {
		inverted := env.ConnectArea(t, "fleet")
		holder := env.ConnectArea(t, "fleet")
		var holderErr error
		done := make(chan struct{})
		go func() { defer close(done); holderErr = holdInOrder(holder, db) }()
		waitForRowLock(t, db)
		err := inverted.Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec(`SELECT 1 FROM provider_instance_operations WHERE id = ? FOR UPDATE`, op.ID).Error; err != nil {
				return err
			}
			return tx.Exec(`SELECT 1 FROM provider_instances WHERE id = 'i1' FOR UPDATE`).Error
		})
		<-done
		require.True(t, isDeadlock(err) || isDeadlock(holderErr), "want a deadlock, got %v / %v", err, holderErr)
	})
}

// waitForRowLock waits until some session holds a row lock on provider_instances.
func waitForRowLock(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, poll(db, `SELECT count(*) FROM pg_locks l JOIN pg_class c ON c.oid = l.relation
		WHERE l.database = (SELECT oid FROM pg_database WHERE datname = current_database())
		AND c.relname = 'provider_instances' AND l.mode = 'RowShareLock' AND l.granted`))
}

const lockWaiterProbe = `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`

// poll waits up to ten seconds for probe to count something. It returns an error rather than
// failing the test, so it can run on any goroutine.
func poll(db *gorm.DB, probe string) error {
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		var n int64
		if err := db.Raw(probe).Scan(&n).Error; err != nil {
			return err
		}
		if n > 0 {
			return nil
		}
	}
	return fmt.Errorf("timed out waiting for: %s", probe)
}

func isDeadlock(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "40P01"
}

// The database keeps an operation's state and its events in step: a change without its event does
// not commit, an event must record the state its operation is in, and no state is journalled twice.
func TestFleetPGJournalStateAndEventsMove(t *testing.T) {
	_, db := journal(t)
	s := New(db)
	ctx := context.Background()
	op, err := s.Request(ctx, request("i1"))
	require.NoError(t, err)
	id := "'" + op.ID + "'"
	progress := `(SELECT last_progress_at FROM provider_instance_operations WHERE id = ` + id + `)`

	refused(t, db, "with no event", `UPDATE provider_instance_operations SET state = 'APPROVED', last_progress_at = now() WHERE id = `+id)
	refused(t, db, "does not match", `INSERT INTO provider_instance_operation_events (instance_id, seq, operation_id, type, at)
		VALUES ('i1', 2, `+id+`, 'APPROVED', now())`)
	refused(t, db, "does not match", `INSERT INTO provider_instance_operation_events (instance_id, seq, operation_id, type, at)
		VALUES ('i1', 2, `+id+`, 'REQUESTED', now() - interval '1 hour')`)
	refused(t, db, "does not match", `INSERT INTO provider_instance_operation_events (instance_id, seq, operation_id, type, at)
		VALUES ('i1', 2, `+id+`, 'APPROVED', `+progress+`)`)
	refused(t, db, "uix_provider_instance_operation_events_operation_type", `INSERT INTO provider_instance_operation_events
		(instance_id, seq, operation_id, type, at) VALUES ('i1', 2, `+id+`, 'REQUESTED', `+progress+`)`)
	refused(t, db, "starts REQUESTED", `INSERT INTO provider_instance_operations (id, project_id, cluster_id, instance_id,
		action, request, request_digest, state, requester_issuer, requester_subject, requester_incarnation, requester_sid,
		request_id, created_at, last_progress_at) VALUES ('x', 'project-a', 'c1', 'i2', 'Upgrade', '{}',
		'sha256:`+string(make64('a'))+`', 'APPROVED', 'i', 's', 'n', 'd', 'r', now(), now())`)
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`UPDATE provider_instance_operations SET state = 'SUCCEEDED', last_progress_at = now() WHERE id = ` + id).Error; err != nil {
			return err
		}
		return tx.Exec(`INSERT INTO provider_instance_operation_events (instance_id, seq, operation_id, type, at)
			VALUES ('i1', 2, ` + id + `, 'SUCCEEDED', ` + progress + `)`).Error
	})
	require.ErrorContains(t, err, "is illegal")

	// Control: the same raw writes, paired and legal, commit.
	err = db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`UPDATE provider_instance_operations SET state = 'APPROVED', last_progress_at = now() WHERE id = ` + id).Error; err != nil {
			return err
		}
		return tx.Exec(`INSERT INTO provider_instance_operation_events (instance_id, seq, operation_id, type, at)
			VALUES ('i1', 2, ` + id + `, 'APPROVED', ` + progress + `)`).Error
	})
	require.NoError(t, err)
	got, err := s.Get(ctx, "project-a", op.ID)
	require.NoError(t, err)
	require.Equal(t, StateApproved, got.State)
	require.Len(t, events(t, s, "i1"), 2)
}

// The database's own checks name their tables through the trigger's schema: a session table of the
// same name cannot stand in for the journal.
func TestFleetPGJournalGuardsIgnoreTheSearchPath(t *testing.T) {
	_, db := journal(t)
	op, err := New(db).Request(context.Background(), request("i1"))
	require.NoError(t, err)
	err = db.Transaction(func(tx *gorm.DB) error {
		for _, sql := range []string{
			`CREATE TEMP TABLE provider_instance_operation_events (instance_id text, seq bigint) ON COMMIT DROP`,
			`INSERT INTO pg_temp.provider_instance_operation_events VALUES ('i1', 5)`,
		} {
			if err := tx.Exec(sql).Error; err != nil {
				return err
			}
		}
		// Control: an unqualified name in this session reaches the stand-in.
		var head int64
		if err := tx.Raw(`SELECT max(seq) FROM provider_instance_operation_events WHERE instance_id = 'i1'`).Scan(&head).Error; err != nil {
			return err
		}
		require.Equal(t, int64(5), head)
		return tx.Exec(`INSERT INTO fleet.provider_instance_operation_events (instance_id, seq, operation_id, type, at)
			VALUES ('i1', 6, ?, 'REQUESTED', ?)`, op.ID, op.LastProgressAt).Error
	})
	require.ErrorContains(t, err, "seq 6 does not follow 1")
}

// A body the ledger can digest exactly is not refused for a number float64 cannot hold.
func TestFleetPGJournalKeepsExactNumbers(t *testing.T) {
	_, db := journal(t)
	r := request("i1")
	r.Request = json.RawMessage(`{"value":1e309}`)
	r.Detail = json.RawMessage(`{"limit":123456789012345678901234567890}`)
	op, err := New(db).Request(context.Background(), r)
	require.NoError(t, err)
	got, err := New(db).Get(context.Background(), "project-a", op.ID)
	require.NoError(t, err)
	require.Equal(t, string(op.Request), string(got.Request))
}

// A request id names one request in its project: a retry returns the journalled operation, and
// the id reused for anything else is refused.
func TestFleetPGJournalRequestIDIsIdempotent(t *testing.T) {
	_, db := journal(t)
	s := New(db)
	ctx := context.Background()
	r := request("i1")
	first, err := s.Request(ctx, r)
	require.NoError(t, err)
	again, err := s.Request(ctx, r)
	require.NoError(t, err)
	require.Equal(t, first.ID, again.ID)
	require.Equal(t, first.CreatedAt, again.CreatedAt)
	require.Len(t, events(t, s, "i1"), 1)

	// The retry still returns the operation once it has settled, instead of journalling another.
	_, err = s.Transition(ctx, move(first, StateRequested, StateCancelled, ada))
	require.NoError(t, err)
	settled, err := s.Request(ctx, r)
	require.NoError(t, err)
	require.Equal(t, first.ID, settled.ID)
	require.Equal(t, StateCancelled, settled.State)

	// Nor does a delete begun since turn the retry away; a new request is refused.
	require.NoError(t, db.Exec(`UPDATE provider_instances SET deleting = true WHERE id = 'i1'`).Error)
	deleting, err := s.Request(ctx, r)
	require.NoError(t, err)
	require.Equal(t, first.ID, deleting.ID)
	_, err = s.Request(ctx, request("i1"))
	require.ErrorIs(t, err, ErrInstanceDeleting)
	require.NoError(t, db.Exec(`UPDATE provider_instances SET deleting = false WHERE id = 'i1'`).Error)

	for name, edit := range map[string]func(*NewOperation){
		"another instance":  func(n *NewOperation) { n.Instance = "i2" },
		"another action":    func(n *NewOperation) { n.Action = "Teardown" },
		"another body":      func(n *NewOperation) { n.Request = json.RawMessage(`{"release":"1.18.0"}`) },
		"another requester": func(n *NewOperation) { n.Requester = bob },
		"another session":   func(n *NewOperation) { n.Requester.Sid = "sid-2" },
	} {
		reused := r
		edit(&reused)
		_, err := s.Request(ctx, reused)
		require.ErrorIs(t, err, ErrRequestReused, name)
	}
	// The same id in another project is another request.
	other := r
	other.Project, other.Instance = "project-b", "j1"
	_, err = s.Request(ctx, other)
	require.NoError(t, err)
	require.Equal(t, int64(2), countRows(t, db, `SELECT count(*) FROM provider_instance_operations`))
}

func TestFleetPGRequestIsStampedAfterTheInstanceLock(t *testing.T) {
	env, db := journal(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	locker := env.ConnectArea(t, "fleet").WithContext(ctx).Begin()
	require.NoError(t, locker.Error)
	defer locker.Rollback()
	require.NoError(t, locker.Exec(`SELECT id FROM provider_instances WHERE id = 'i1' FOR UPDATE`).Error)

	start := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	var clock atomic.Int64
	clock.Store(start.UnixNano())
	writer := New(env.ConnectArea(t, "fleet")).WithClock(func() time.Time {
		return time.Unix(0, clock.Load()).UTC()
	})
	type outcome struct {
		op  Operation
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		op, err := writer.Request(ctx, request("i1"))
		done <- outcome{op, err}
	}()
	require.Eventually(t, func() bool {
		var waiting int64
		err := db.Raw(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database()
			AND wait_event_type = 'Lock'`).Scan(&waiting).Error
		return err == nil && waiting == 1
	}, 5*time.Second, 10*time.Millisecond)
	want := start.Add(time.Minute)
	clock.Store(want.UnixNano())
	require.NoError(t, locker.Commit().Error)
	got := <-done
	require.NoError(t, got.err)
	stored, err := writer.Get(ctx, "project-a", got.op.ID)
	require.NoError(t, err)
	require.True(t, stored.CreatedAt.Equal(want), "stored request time %s, want %s", stored.CreatedAt, want)
	require.True(t, stored.LastProgressAt.Equal(want))
	ev := events(t, writer, "i1")
	require.Len(t, ev, 1)
	require.True(t, ev[0].At.Equal(want))
}

func countRows(t *testing.T, db *gorm.DB, sql string) int64 {
	t.Helper()
	var n int64
	require.NoError(t, db.Raw(sql).Scan(&n).Error)
	return n
}

// The request reads back as the exact bytes its digest covers, whatever order Postgres would
// keep the keys in; a NUL the store cannot keep is refused up front.
func TestFleetPGJournalRequestBytesAndNUL(t *testing.T) {
	_, db := journal(t)
	s := New(db)
	ctx := context.Background()
	r := request("i1")
	r.Request = json.RawMessage(`{"z":1,"aa":2}`)
	op, err := s.Request(ctx, r)
	require.NoError(t, err)
	got, err := s.Get(ctx, "project-a", op.ID)
	require.NoError(t, err)
	require.Equal(t, `{"aa":2,"z":1}`, string(got.Request))

	nul := request("i2")
	nul.Request = json.RawMessage(`{"name":"a\u0000b"}`)
	_, err = s.Request(ctx, nul)
	require.ErrorIs(t, err, ErrInvalid)
	nul = request("i2")
	nul.Detail = json.RawMessage(`{"note":"\u0000"}`)
	_, err = s.Request(ctx, nul)
	require.ErrorIs(t, err, ErrInvalid)
	nul = request("i2")
	nul.Request = json.RawMessage(`{"a\u0000":1}`)
	_, err = s.Request(ctx, nul)
	require.ErrorIs(t, err, ErrInvalid, "a NUL in a key")
	// An escaped backslash before u0000 is six ordinary characters, not a NUL, and is kept.
	escaped := request("i2")
	escaped.Request = json.RawMessage(`{"path":"C:\\u0000"}`)
	escaped.Detail = json.RawMessage(`{"note":"\\u0000"}`)
	kept, err := s.Request(ctx, escaped)
	require.NoError(t, err)
	got, err = s.Get(ctx, "project-a", kept.ID)
	require.NoError(t, err)
	require.Equal(t, `{"path":"C:\\u0000"}`, string(got.Request))

	for name, call := range map[string]func() error{
		"get without project": func() error { _, err := s.Get(ctx, "", op.ID); return err },
		"get without id":      func() error { _, err := s.Get(ctx, "project-a", ""); return err },
		"events without project": func() error {
			_, err := s.Events(ctx, "", "i1", 0, 10)
			return err
		},
		"events without instance": func() error { _, err := s.Events(ctx, "project-a", "", 0, 10); return err },
		"events before the start": func() error { _, err := s.Events(ctx, "project-a", "i1", -1, 10); return err },
	} {
		require.ErrorIs(t, call(), ErrInvalid, name)
	}
}

// Two requests with one request id on two instances: the second waits on the first's uncommitted
// row and is refused as a reused id once the first commits, not handed a raw database error.
func TestFleetPGJournalConcurrentRequestIDReuse(t *testing.T) {
	env, db := journal(t)
	ctx := context.Background()
	r := request("i1")
	holder := env.ConnectArea(t, "fleet").Begin()
	require.NoError(t, holder.Error)
	_, err := New(holder).Request(ctx, r)
	require.NoError(t, err)

	second := r
	second.Instance = "i2"
	var reuseErr error
	done := make(chan struct{})
	contender := New(env.ConnectArea(t, "fleet"))
	go func() { defer close(done); _, reuseErr = contender.Request(ctx, second) }()
	require.NoError(t, poll(db, lockWaiterProbe))
	require.NoError(t, holder.Commit().Error)
	<-done
	require.ErrorIs(t, reuseErr, ErrRequestReused)
	require.Equal(t, int64(1), countRows(t, db, `SELECT count(*) FROM provider_instance_operations`))
}
