// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package commitpoint

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/devicechain-io/dc-microservice/approval"

	"github.com/devicechain-io/dc-fleet/internal/pgtest"
	"github.com/devicechain-io/dc-fleet/opjournal"
	"github.com/devicechain-io/dc-fleet/schema"
	"github.com/devicechain-io/dc-fleet/settings"
	"github.com/devicechain-io/dc-fleet/stepapproval"
)

const issuer = "https://id.example"

var (
	t0  = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	ada = Session{Issuer: issuer, Subject: "ada", Incarnation: "inc-1", Sid: "sid-1"}
	bob = Session{Issuer: issuer, Subject: "bob", Incarnation: "inc-7", Sid: "sid-9"}
	cy  = Session{Issuer: issuer, Subject: "cy", Incarnation: "inc-3", Sid: "sid-3"}
	eff = settings.Resolve(nil, nil)
)

// fake is user-management's standing answer, with the faults a real one can have.
type fake struct {
	mu        sync.Mutex
	errAnswer bool
	stands    map[Session]bool
	err       error
	delay     time.Duration
	extra     bool
	drop      bool
	twice     bool
	asked     [][]Session
	// authorities holds the authorities each call asked about, beside asked.
	authorities [][]string
	advance     func()
}

func (f *fake) SessionStanding(_ context.Context, sessions []Session, authorities []string) ([]SessionStanding, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, sessions)
	f.authorities = append(f.authorities, authorities)
	if f.advance != nil {
		f.advance()
	}
	if f.delay > 0 {
		time.Sleep(f.delay)
	}
	if f.err != nil {
		return nil, f.err
	}
	var out []SessionStanding
	for i, s := range sessions {
		if f.drop && i == 0 {
			continue
		}
		out = append(out, SessionStanding{Session: s, Standing: f.stands[s]})
		if f.twice {
			out = append(out, SessionStanding{Session: s, Standing: f.stands[s]})
		}
	}
	if f.extra {
		out = append(out, SessionStanding{Session: cy, Standing: true})
	}
	if f.errAnswer {
		return out, errors.New("the answer is incomplete")
	}
	return out, nil
}

func allStand() *fake { return &fake{stands: map[Session]bool{ada: true, bob: true, cy: true}} }

type fixture struct {
	env      *pgtest.Env
	db       *gorm.DB
	journal  *opjournal.Store
	op       opjournal.Operation
	terms    approval.Terms
	digest   string
	clock    time.Time
	standing *fake
	c        *Committer
}

// setup journals an Upgrade of i1 requested by ada at t0, with bob holding the approve grant.
func setup(t *testing.T, action string) *fixture {
	t.Helper()
	env := pgtest.OpenArea(t, "fleet")
	db := env.Gorm
	require.NoError(t, gormigrate.New(db, gormigrate.DefaultOptions, schema.Migrations).Migrate())
	for _, sql := range []string{
		`INSERT INTO provider_projects (id) VALUES ('project-a'), ('project-b')`,
		`INSERT INTO provider_clusters (id, project_id, registered_enrollment_uid) VALUES ('c1', 'project-a', 'e1')`,
		`INSERT INTO provider_instances (id, project_id, cluster_id, enrollment_uid, instance_name) VALUES
			('i1', 'project-a', 'c1', 'e1', 'one')`,
	} {
		require.NoError(t, db.Exec(sql).Error, sql)
	}
	grant(t, db, bob, stepapproval.AuthorityApprove)
	f := &fixture{env: env, db: db, clock: t0, standing: allStand()}
	f.journal = opjournal.New(db).WithClock(func() time.Time { return f.clock })
	op, err := f.journal.Request(context.Background(), opjournal.NewOperation{Project: "project-a", Instance: "i1",
		Action: action, Request: json.RawMessage(`{"release":"1.17.0"}`), Requester: ada, RequestID: "req-1"})
	require.NoError(t, err)
	f.op = op
	f.terms, err = stepapproval.Terms(stepapproval.Step{Project: "project-a", Token: op.ID, Version: 1, Operation: op.ID,
		Ordinal: 1, Action: stepapproval.Action(action), Instance: "i1", PlanDigest: op.RequestDigest,
		ShownDigest: op.RequestDigest, Requester: "ada", RequestedAt: op.CreatedAt}, eff)
	require.NoError(t, err)
	f.digest, err = approval.Digest(f.terms)
	require.NoError(t, err)
	f.c = f.committer(db)
	return f
}

func (f *fixture) committer(db *gorm.DB) *Committer {
	c := New(db, f.standing)
	c.now = func() time.Time { return f.clock }
	return c
}

func grant(t *testing.T, db *gorm.DB, s Session, permission string) {
	t.Helper()
	require.NoError(t, db.Exec(`INSERT INTO provider_project_grants (project_id, issuer, subject, incarnation, permission)
		VALUES ('project-a', ?, ?, ?, ?)`, s.Issuer, s.Subject, s.Incarnation, permission).Error)
}

// approve records s's approval at the clock, with a fresh second factor.
func (f *fixture) approve(t *testing.T, s Session) {
	t.Helper()
	stepUp := f.clock.Add(-30 * time.Second)
	require.NoError(t, f.c.Approve(context.Background(), "project-a", f.op.ID,
		Approval{Approver: s, TermsDigest: f.digest, StepUpAt: &stepUp}))
}

func (f *fixture) commit(t *testing.T) Result {
	t.Helper()
	r, err := f.c.Commit(context.Background(), "project-a", f.op.ID, f.terms, eff)
	require.NoError(t, err)
	return r
}

func (f *fixture) count(t *testing.T, sql string) int64 {
	t.Helper()
	var n int64
	require.NoError(t, f.db.Raw(sql).Scan(&n).Error)
	return n
}

func (f *fixture) state(t *testing.T) opjournal.State {
	t.Helper()
	op, err := f.journal.Get(context.Background(), "project-a", f.op.ID)
	require.NoError(t, err)
	return op.State
}

// requireNothingDispatched asserts the operation is untouched by a commit that did not admit.
func (f *fixture) requireNothingDispatched(t *testing.T) {
	t.Helper()
	require.Equal(t, opjournal.StateRequested, f.state(t))
	require.Zero(t, f.count(t, `SELECT count(*) FROM provider_instance_operation_dispatches`))
	require.Zero(t, f.count(t, `SELECT count(*) FROM provider_instance_operation_approvals WHERE consumed_at IS NOT NULL`))
	_, err := f.c.Dispatched(context.Background(), "project-a", f.op.ID)
	require.ErrorIs(t, err, opjournal.ErrNotFound)
}

func expectDecision(t *testing.T, r Result, outcome approval.Outcome, code approval.Code) {
	t.Helper()
	require.Equal(t, outcome, r.Decision.Outcome, "%s/%s: %s", r.Decision.Outcome, r.Decision.Code, r.Decision.Detail)
	require.Equal(t, code, r.Decision.Code, r.Decision.Detail)
}

func TestFleetPGCommitAdmitsAndDispatchesOnce(t *testing.T) {
	f := setup(t, "Upgrade")
	f.clock = t0.Add(time.Minute)
	f.approve(t, bob)
	f.clock = t0.Add(2 * time.Minute)
	r := f.commit(t)
	expectDecision(t, r, approval.Admit, "")
	require.NotNil(t, r.Dispatch)

	want := `{"action":"Upgrade","approvers":[{"at":"2026-12-10T12:01:00Z","incarnation":"inc-7","issuer":"https://id.example",` +
		`"sid":"sid-9","subject":"bob"}],"cluster":"c1","dispatchedAt":"2026-12-10T12:02:00Z","instance":"i1",` +
		`"operation":"` + f.op.ID + `","project":"project-a","requestDigest":"` + f.op.RequestDigest +
		`","termsDigest":"` + f.digest + `"}`
	require.Equal(t, want, string(r.Dispatch.Record))
	var stored struct{ Record, RecordDigest string }
	require.NoError(t, f.db.Raw(`SELECT record, record_digest FROM provider_instance_operation_dispatches WHERE operation_id = ?`,
		f.op.ID).Scan(&stored).Error)
	require.Equal(t, want, stored.Record)
	require.Equal(t, r.Dispatch.RecordDigest, stored.RecordDigest)

	require.Equal(t, opjournal.StateDispatched, f.state(t))
	ev, err := f.journal.Events(context.Background(), "project-a", "i1", 0, 10)
	require.NoError(t, err)
	require.Len(t, ev, 3)
	require.Equal(t, []opjournal.State{opjournal.StateRequested, opjournal.StateApproved, opjournal.StateDispatched},
		[]opjournal.State{ev[0].Type, ev[1].Type, ev[2].Type})
	require.JSONEq(t, `{"recordDigest":"`+r.Dispatch.RecordDigest+`","termsDigest":"`+f.digest+`"}`, string(ev[2].Detail))
	// The events are stamped from the committer's clock, the record's.
	require.Equal(t, r.Dispatch.DispatchedAt, ev[1].At)
	require.Equal(t, r.Dispatch.DispatchedAt, ev[2].At)
	require.Equal(t, int64(1), f.count(t, `SELECT count(*) FROM provider_instance_operation_approvals WHERE consumed_at IS NOT NULL`))

	// Standing was asked about the approver (with the authority) and the requester (with none).
	require.Equal(t, [][]Session{{bob}, {ada}}, f.standing.asked)
	require.Equal(t, [][]string{{stepapproval.AuthorityApprove}, nil}, f.standing.authorities)

	// A requester that lost the answer reads back the same record, in its own project only.
	stored2, err := f.c.Dispatched(context.Background(), "project-a", f.op.ID)
	require.NoError(t, err)
	require.Equal(t, *r.Dispatch, stored2)
	_, err = f.c.Dispatched(context.Background(), "project-b", f.op.ID)
	require.ErrorIs(t, err, opjournal.ErrNotFound)
	_, err = f.c.Dispatched(context.Background(), "", f.op.ID)
	require.ErrorIs(t, err, ErrInvalid)
	_, err = f.c.Dispatched(context.Background(), "project-a", "")
	require.ErrorIs(t, err, ErrInvalid)

	// A second commit finds the step consumed and writes nothing.
	again := f.commit(t)
	expectDecision(t, again, approval.Refuse, approval.CodeAlreadyConsumed)
	require.Len(t, f.standing.asked, 2, "a consumed step asks nobody")
	require.Equal(t, int64(1), f.count(t, `SELECT count(*) FROM provider_instance_operation_dispatches`))
	_, err = f.journal.Transition(context.Background(), opjournal.Change{Project: "project-a", Operation: f.op.ID,
		From: opjournal.StateDispatched, To: opjournal.StateSucceeded})
	require.NoError(t, err)
	require.ErrorIs(t, f.c.Approve(context.Background(), "project-a", f.op.ID,
		Approval{Approver: cy, TermsDigest: f.digest}), opjournal.ErrStale)
}

func TestFleetPGCommitTwoReplicasAdmitOne(t *testing.T) {
	f := setup(t, "Upgrade")
	f.clock = t0.Add(time.Minute)
	f.approve(t, bob)
	f.clock = t0.Add(2 * time.Minute)

	const replicas = 6
	results := make([]Result, replicas)
	errs := make([]error, replicas)
	var wg sync.WaitGroup
	for i := range replicas {
		c := f.committer(f.env.ConnectArea(t, "fleet"))
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], errs[i] = c.Commit(context.Background(), "project-a", f.op.ID, f.terms, eff)
		}()
	}
	wg.Wait()
	admitted := 0
	for i := range replicas {
		require.NoError(t, errs[i])
		if results[i].Decision.Outcome == approval.Admit {
			admitted++
			continue
		}
		expectDecision(t, results[i], approval.Refuse, approval.CodeAlreadyConsumed)
	}
	require.Equal(t, 1, admitted)
	require.Equal(t, int64(1), f.count(t, `SELECT count(*) FROM provider_instance_operation_dispatches`))
	require.Equal(t, int64(3), f.count(t, `SELECT count(*) FROM provider_instance_operation_events`))
}

// Every way the standing answer can fail refuses, and leaves the step undispatched.
func TestFleetPGCommitRefusesWhenStandingFails(t *testing.T) {
	for name, tc := range map[string]struct {
		fault func(*fixture)
		code  approval.Code
	}{
		"error":                          {func(f *fixture) { f.standing.err = errors.New("connection refused") }, approval.CodeAuthorityUnavailable},
		"late":                           {func(f *fixture) { f.c.answerTimeout = 20 * time.Millisecond; f.standing.delay = 60 * time.Millisecond }, approval.CodeAuthorityUnavailable},
		"a session not asked":            {func(f *fixture) { f.standing.extra = true }, approval.CodeAuthorityUnavailable},
		"a session missing":              {func(f *fixture) { f.standing.drop = true }, approval.CodeAuthorityUnavailable},
		"another session in its place":   {func(f *fixture) { f.standing.drop, f.standing.extra = true, true }, approval.CodeAuthorityUnavailable},
		"an error beside a whole answer": {func(f *fixture) { f.standing.errAnswer = true }, approval.CodeAuthorityUnavailable},
		"a session twice":                {func(f *fixture) { f.standing.twice = true }, approval.CodeAuthorityUnavailable},
		"answer goes stale": {func(f *fixture) {
			f.standing.advance = func() { f.clock = f.clock.Add(31 * time.Second) }
		}, approval.CodeAuthorityUnavailable},
		"approver signed out":  {func(f *fixture) { f.standing.stands[bob] = false }, approval.CodeNotApproved},
		"requester signed out": {func(f *fixture) { f.standing.stands[ada] = false }, approval.CodeNotApproved},
		"grant revoked": {func(f *fixture) {
			require.NoError(t, f.db.Exec(`DELETE FROM provider_project_grants WHERE subject = 'bob'`).Error)
		}, approval.CodeNotApproved},
		"identity re-created": {func(f *fixture) {
			require.NoError(t, f.db.Exec(`UPDATE provider_project_grants SET incarnation = 'inc-8' WHERE subject = 'bob'`).Error)
		}, approval.CodeNotApproved},
		"only the destructive authority": {func(f *fixture) {
			require.NoError(t, f.db.Exec(`UPDATE provider_project_grants SET permission = ? WHERE subject = 'bob'`,
				stepapproval.AuthorityApproveDestructive).Error)
		}, approval.CodeNotApproved},
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t, "Upgrade")
			f.clock = t0.Add(time.Minute)
			f.approve(t, bob)
			f.clock = t0.Add(2 * time.Minute)
			tc.fault(f)
			r := f.commit(t)
			require.Equal(t, approval.Refuse, r.Decision.Outcome, "%s: %s/%s %s", name, r.Decision.Outcome, r.Decision.Code, r.Decision.Detail)
			if tc.code != approval.CodeNotApproved {
				require.Equal(t, tc.code, r.Decision.Code, r.Decision.Detail)
			}
			require.Nil(t, r.Dispatch)
			f.requireNothingDispatched(t)
		})
	}
	// Control: the same fixture with no fault admits.
	f := setup(t, "Upgrade")
	f.clock = t0.Add(time.Minute)
	f.approve(t, bob)
	f.clock = t0.Add(2 * time.Minute)
	expectDecision(t, f.commit(t), approval.Admit, "")
}

// The terms must describe this operation; terms the step rule would not build end it.
func TestFleetPGCommitBindsTheTerms(t *testing.T) {
	for name, edit := range map[string]func(*approval.Terms){
		"another token":     func(tm *approval.Terms) { tm.Token = "other" },
		"another project":   func(tm *approval.Terms) { tm.Tenant = "project-b" },
		"another request":   func(tm *approval.Terms) { tm.Subject.Digest = "sha256:" + zeros },
		"another instance":  func(tm *approval.Terms) { tm.Scope.Target.Ref = "i2" },
		"another action":    func(tm *approval.Terms) { tm.Bounds.Kinds = []string{"instance.Teardown"} },
		"another requester": func(tm *approval.Terms) { tm.Proposer.Principal = "cy" },
		"backdated":         func(tm *approval.Terms) { tm.Expiry.RequestedAt = tm.Expiry.RequestedAt.Add(-time.Hour) },
		"postdated":         func(tm *approval.Terms) { tm.Expiry.RequestedAt = tm.Expiry.RequestedAt.Add(time.Microsecond) },
		"two authorities": func(tm *approval.Terms) {
			tm.Approvers.Authorities = []string{stepapproval.AuthorityApprove, stepapproval.AuthorityApproveDestructive}
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t, "Upgrade")
			edit(&f.terms)
			f.clock = t0.Add(2 * time.Minute)
			expectDecision(t, f.commit(t), approval.Refuse, approval.CodeInvalidEnvelope)
			f.requireNothingDispatched(t)
		})
	}

	t.Run("not the rule's terms end the operation", func(t *testing.T) {
		f := setup(t, "Upgrade")
		f.terms.Approvers.Required, f.terms.Approvers.SelfRule = 2, approval.SelfNever
		var err error
		f.digest, err = approval.Digest(f.terms)
		require.NoError(t, err)
		grant(t, f.db, cy, stepapproval.AuthorityApprove)
		f.clock = t0.Add(time.Minute)
		f.approve(t, bob)
		f.approve(t, cy)
		f.clock = t0.Add(2 * time.Minute)
		expectDecision(t, f.commit(t), approval.Refuse, approval.CodeInvalidEnvelope)
		require.Equal(t, opjournal.StateRefused, f.state(t))
		require.Zero(t, f.count(t, `SELECT count(*) FROM provider_instance_operation_dispatches`))
	})

	t.Run("expired terms end the operation", func(t *testing.T) {
		f := setup(t, "Upgrade")
		f.clock = t0.Add(time.Minute)
		f.approve(t, bob)
		f.clock = f.terms.Expiry.ExpiresAt.Add(time.Second)
		expectDecision(t, f.commit(t), approval.Refuse, approval.CodeEnvelopeExpired)
		require.Equal(t, opjournal.StateExpired, f.state(t))
	})

	t.Run("no approval yet leaves the operation waiting", func(t *testing.T) {
		f := setup(t, "Upgrade")
		f.clock = t0.Add(2 * time.Minute)
		r := f.commit(t)
		require.NotEqual(t, approval.Admit, r.Decision.Outcome)
		f.requireNothingDispatched(t)
	})
}

const zeros = "0000000000000000000000000000000000000000000000000000000000000000"

// A sole administrator may approve their own routine step after the cooling-off; a second
// eligible approver takes that away.
func TestFleetPGCommitSoleAdmin(t *testing.T) {
	selfApprove := func(t *testing.T, f *fixture) {
		f.clock = t0.Add(approval.CoolingOff + time.Minute)
		stepUp := f.clock.Add(-30 * time.Second)
		require.NoError(t, f.c.Approve(context.Background(), "project-a", f.op.ID, Approval{Approver: ada,
			TermsDigest: f.digest, StepUpAt: &stepUp, SelfApproved: true, Confirmation: approval.ExpectedConfirmation(f.terms)}))
		f.clock = f.clock.Add(time.Minute)
	}
	f := setup(t, "Upgrade")
	require.NoError(t, f.db.Exec(`DELETE FROM provider_project_grants`).Error)
	grant(t, f.db, ada, stepapproval.AuthorityApprove)
	selfApprove(t, f)
	expectDecision(t, f.commit(t), approval.Admit, "")

	f = setup(t, "Upgrade")
	grant(t, f.db, ada, stepapproval.AuthorityApprove)
	selfApprove(t, f)
	r := f.commit(t)
	require.Equal(t, approval.Refuse, r.Decision.Outcome)
	f.requireNothingDispatched(t)
}

func TestFleetPGApproveRefusals(t *testing.T) {
	f := setup(t, "Upgrade")
	ctx := context.Background()
	for name, a := range map[string]Approval{
		"no sid":         {Approver: Session{Issuer: issuer, Subject: "bob", Incarnation: "inc-7"}, TermsDigest: "sha256:" + zeros},
		"no incarnation": {Approver: Session{Issuer: issuer, Subject: "bob", Sid: "s"}, TermsDigest: "sha256:" + zeros},
		"bad digest":     {Approver: bob, TermsDigest: "sha256:abc"},
	} {
		require.ErrorIs(t, f.c.Approve(ctx, "project-a", f.op.ID, a), ErrInvalid, name)
	}
	require.ErrorIs(t, f.c.Approve(ctx, "", f.op.ID, Approval{Approver: bob, TermsDigest: f.digest}), ErrInvalid)
	require.ErrorIs(t, f.c.Approve(ctx, "project-b", f.op.ID, Approval{Approver: bob, TermsDigest: f.digest}), opjournal.ErrNotFound)
	// Idempotent per approver session and terms.
	f.approve(t, bob)
	f.approve(t, bob)
	require.Equal(t, int64(1), f.count(t, `SELECT count(*) FROM provider_instance_operation_approvals`))
}

func refusedSQL(t *testing.T, db *gorm.DB, want, sql string, args ...any) {
	t.Helper()
	err := db.Exec(sql, args...).Error
	require.Error(t, err, sql)
	require.Contains(t, err.Error(), want, sql)
}

func TestFleetPGCommitDatabaseGuards(t *testing.T) {
	f := setup(t, "Upgrade")
	f.clock = t0.Add(time.Minute)
	f.approve(t, bob)
	db, id := f.db, f.op.ID

	refusedSQL(t, db, "only consumption", `UPDATE provider_instance_operation_approvals SET confirmation = 'x'`)
	refusedSQL(t, db, "only consumption", `UPDATE provider_instance_operation_approvals SET consumed_at = now(), self_approved = true`)
	refusedSQL(t, db, "not permitted", `DELETE FROM provider_instance_operation_approvals`)
	refusedSQL(t, db, "not permitted", `TRUNCATE provider_instance_operation_approvals`)
	refusedSQL(t, db, "given unconsumed", `INSERT INTO provider_instance_operation_approvals (operation_id, terms_digest,
		approver_issuer, approver_subject, approver_incarnation, approver_sid, at, consumed_at)
		VALUES (?, ?, 'i', 's', 'n', 'd', now(), now())`, id, f.digest)
	refusedSQL(t, db, "not APPROVED", `INSERT INTO provider_instance_operation_dispatches (operation_id, terms_digest, record,
		record_digest, dispatched_at) VALUES (?, ?, '{}', ?, now())`, id, f.digest, f.digest)
	// Entering DISPATCHED without a dispatch record does not commit, even with its events.
	err := db.Transaction(func(tx *gorm.DB) error {
		j := opjournal.New(tx)
		if _, err := j.TransitionIn(tx, opjournal.Change{Project: "project-a", Operation: id, From: opjournal.StateRequested,
			To: opjournal.StateApproved}); err != nil {
			return err
		}
		_, err := j.TransitionIn(tx, opjournal.Change{Project: "project-a", Operation: id, From: opjournal.StateApproved,
			To: opjournal.StateDispatched})
		return err
	})
	require.ErrorContains(t, err, "no dispatch record")
	require.Equal(t, opjournal.StateRequested, f.state(t))

	// Consumption is written once.
	require.NoError(t, db.Exec(`UPDATE provider_instance_operation_approvals SET consumed_at = now()`).Error)
	refusedSQL(t, db, "only consumption", `UPDATE provider_instance_operation_approvals SET consumed_at = now() + interval '1 hour'`)

	f.clock = t0.Add(2 * time.Minute)
	// With the approval consumed, nothing is left to count.
	r := f.commit(t)
	require.NotEqual(t, approval.Admit, r.Decision.Outcome)

	// A dispatch cannot be rewritten or removed once written.
	g := setup(t, "Upgrade")
	g.clock = t0.Add(time.Minute)
	g.approve(t, bob)
	g.clock = t0.Add(2 * time.Minute)
	expectDecision(t, g.commit(t), approval.Admit, "")
	refusedSQL(t, g.db, "not permitted", `UPDATE provider_instance_operation_dispatches SET record = '{}'`)
	refusedSQL(t, g.db, "not permitted", `DELETE FROM provider_instance_operation_dispatches`)
	refusedSQL(t, g.db, "not permitted", `TRUNCATE provider_instance_operation_dispatches`)
	refusedSQL(t, g.db, "not REQUESTED", `INSERT INTO provider_instance_operation_approvals (operation_id, terms_digest,
		approver_issuer, approver_subject, approver_incarnation, approver_sid, at) VALUES (?, ?, 'i', 's', 'n', 'd', now())`,
		g.op.ID, g.digest)
}

// A grant revoked while the commit is deciding is seen: the commit waits for the revocation's
// transaction and reads its outcome, so the step is not dispatched on the revoked grant.
func TestFleetPGCommitSeesAConcurrentRevocation(t *testing.T) {
	f := setup(t, "Upgrade")
	f.clock = t0.Add(time.Minute)
	f.approve(t, bob)
	f.clock = t0.Add(2 * time.Minute)

	revoker := f.env.ConnectArea(t, "fleet").Begin()
	require.NoError(t, revoker.Error)
	require.NoError(t, revoker.Exec(`DELETE FROM provider_project_grants WHERE subject = 'bob'`).Error)

	c := f.committer(f.env.ConnectArea(t, "fleet"))
	var r Result
	var err error
	done := make(chan struct{})
	go func() {
		defer close(done)
		r, err = c.Commit(context.Background(), "project-a", f.op.ID, f.terms, eff)
	}()
	// The commit must wait on the revoker's row lock before it decides.
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var waiting int64
		require.NoError(t, f.db.Raw(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database()
			AND wait_event_type = 'Lock'`).Scan(&waiting).Error)
		if waiting > 0 {
			break
		}
		select {
		case <-done:
			t.Fatalf("the commit decided without waiting for the revocation: %+v %v", r.Decision, err)
		default:
		}
		require.True(t, time.Now().Before(deadline), "the commit never waited on the revocation")
	}
	require.NoError(t, revoker.Commit().Error)
	<-done
	require.NoError(t, err)
	require.NotEqual(t, approval.Admit, r.Decision.Outcome)
	f.requireNothingDispatched(t)
}

// Only the approvals the decision counted are recorded and consumed; one given after standing
// was asked neither counts nor holds the commit.
func TestFleetPGCommitRecordsWhatCounted(t *testing.T) {
	f := setup(t, "Upgrade")
	grant(t, f.db, cy, stepapproval.AuthorityApprove)
	f.clock = t0.Add(time.Minute)
	f.approve(t, bob)
	// cy's second factor is older than the terms allow, so cy's approval does not count.
	stale := f.clock.Add(-time.Hour)
	require.NoError(t, f.c.Approve(context.Background(), "project-a", f.op.ID,
		Approval{Approver: cy, TermsDigest: f.digest, StepUpAt: &stale}))
	f.clock = t0.Add(2 * time.Minute)
	dee := Session{Issuer: issuer, Subject: "dee", Incarnation: "inc-4", Sid: "sid-4"}
	grant(t, f.db, dee, stepapproval.AuthorityApprove)
	once := sync.Once{}
	f.standing.advance = func() {
		once.Do(func() {
			stepUp := f.clock.Add(-time.Second)
			require.NoError(t, f.c.Approve(context.Background(), "project-a", f.op.ID,
				Approval{Approver: dee, TermsDigest: f.digest, StepUpAt: &stepUp}))
		})
	}
	r := f.commit(t)
	expectDecision(t, r, approval.Admit, "")
	var record struct {
		Approvers []struct{ Subject string }
	}
	require.NoError(t, json.Unmarshal(r.Dispatch.Record, &record))
	require.Len(t, record.Approvers, 1)
	require.Equal(t, "bob", record.Approvers[0].Subject)
	var consumed []string
	require.NoError(t, f.db.Raw(`SELECT approver_subject FROM provider_instance_operation_approvals
		WHERE consumed_at IS NOT NULL ORDER BY approver_subject`).Scan(&consumed).Error)
	require.Equal(t, []string{"bob"}, consumed)
	require.Equal(t, [][]Session{{bob, cy}, {ada}}, f.standing.asked, "dee was not asked about")
}

// Two approvals the decision cannot tell apart (one subject and session, two issuers) refuse:
// neither lends the other its standing.
func TestFleetPGCommitRefusesIndistinctApprovers(t *testing.T) {
	f := setup(t, "Upgrade")
	f.clock = t0.Add(time.Minute)
	f.approve(t, bob)
	twin := Session{Issuer: "https://other.example", Subject: bob.Subject, Incarnation: "inc-1", Sid: bob.Sid}
	f.approve(t, twin)
	f.standing.stands[twin] = true
	f.clock = t0.Add(2 * time.Minute)
	expectDecision(t, f.commit(t), approval.Refuse, approval.CodeAuthorityUnavailable)
	f.requireNothingDispatched(t)
}

// A decision whose deadline passes while its dispatch is written is rolled back.
func TestFleetPGCommitLapsesWhileWriting(t *testing.T) {
	f := setup(t, "Upgrade")
	f.clock = t0.Add(time.Minute)
	f.approve(t, bob)
	f.clock = t0.Add(2 * time.Minute)
	f.c.written = func() { f.clock = f.clock.Add(f.c.answerLife) }
	r := f.commit(t)
	expectDecision(t, r, approval.Refuse, approval.CodeAuthorityUnavailable)
	require.Nil(t, r.Dispatch)
	f.requireNothingDispatched(t)
	require.Equal(t, int64(1), f.count(t, `SELECT count(*) FROM provider_instance_operation_events`))

	// Control: a clock that only reaches the last instant before the deadline commits.
	f.clock = t0.Add(3 * time.Minute)
	f.c.written = func() { f.clock = f.clock.Add(f.c.answerLife - time.Microsecond) }
	expectDecision(t, f.commit(t), approval.Admit, "")
}

// An approval written straight to the table while a cancellation of its operation is still
// uncommitted waits for it, and is refused once it commits: the guard does not read around it.
func TestFleetPGApprovalGuardWaitsForAStateChange(t *testing.T) {
	f := setup(t, "Upgrade")
	canceller := f.env.ConnectArea(t, "fleet").Begin()
	require.NoError(t, canceller.Error)
	_, err := opjournal.New(canceller).TransitionIn(canceller, opjournal.Change{Project: "project-a", Operation: f.op.ID,
		From: opjournal.StateRequested, To: opjournal.StateCancelled, Actor: ada})
	require.NoError(t, err)

	writer := f.env.ConnectArea(t, "fleet")
	done := make(chan error, 1)
	go func() {
		done <- writer.Exec(`INSERT INTO provider_instance_operation_approvals (operation_id, terms_digest, approver_issuer,
			approver_subject, approver_incarnation, approver_sid, at) VALUES (?, ?, 'i', 's', 'n', 'd', now())`,
			f.op.ID, f.digest).Error
	}()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var waiting int64
		require.NoError(t, f.db.Raw(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database()
			AND wait_event_type = 'Lock'`).Scan(&waiting).Error)
		if waiting > 0 {
			break
		}
		select {
		case err := <-done:
			canceller.Rollback()
			t.Fatalf("the approval was decided without waiting for the cancellation: %v", err)
		default:
		}
		require.True(t, time.Now().Before(deadline), "the approval never waited on the cancellation")
	}
	require.NoError(t, canceller.Commit().Error)
	err = <-done
	require.Error(t, err)
	require.Contains(t, err.Error(), "not REQUESTED")
	require.Zero(t, f.count(t, `SELECT count(*) FROM provider_instance_operation_approvals`))
}
