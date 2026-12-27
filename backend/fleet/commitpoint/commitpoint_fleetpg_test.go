// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package commitpoint

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"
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
	advance   func()
}

func (f *fake) SessionStanding(_ context.Context, sessions []Session) ([]SessionStanding, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, sessions)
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
	return setupExpiring(t, action, nil)
}

// setupExpiring is setup with the request's wait for approval ending at expires.
func setupExpiring(t *testing.T, action string, expires *time.Time) *fixture {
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
		Action: action, Request: json.RawMessage(`{"release":"1.17.0"}`), Requester: ada, RequestID: "req-1",
		ExpiresAt: expires})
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
	c := New(db, issuer, f.standing)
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
	events, err := f.journal.Events(context.Background(), f.op.Project, f.op.Instance, 0, 10)
	require.NoError(t, err)
	require.Len(t, events, 1)
	require.Equal(t, f.op.ID, events[0].Operation)
	require.Equal(t, opjournal.StateRequested, events[0].Type)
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
	require.Equal(t, fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(want))), r.Dispatch.RecordDigest)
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

	// Standing was asked about the approver, then the requester.
	require.Equal(t, [][]Session{{bob}, {ada}}, f.standing.asked)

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
	// Every replica has its answers before any begins its transaction, so all of them pass the
	// unlocked state check and contend for the operation's lock.
	// A replica that never reaches the barrier fails the test instead of hanging it.
	var answered sync.WaitGroup
	answered.Add(replicas)
	all := make(chan struct{})
	go func() { answered.Wait(); close(all) }()
	for i := range replicas {
		db := f.env.ConnectArea(t, "fleet")
		require.NoError(t, db.Exec(`SELECT 1`).Error)
		c := f.committer(db)
		c.asked = func() {
			answered.Done()
			select {
			case <-all:
			case <-time.After(20 * time.Second):
				t.Error("a replica never reached the barrier")
			}
		}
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
	require.Len(t, f.standing.asked, 2*replicas, "every replica asked before any decided")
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
		"approver signed out":  {func(f *fixture) { f.standing.stands[bob] = false }, approval.CodeAuthorityRevoked},
		"requester signed out": {func(f *fixture) { f.standing.stands[ada] = false }, approval.CodeAuthorityRevoked},
		"grant revoked": {func(f *fixture) {
			require.NoError(t, f.db.Exec(`DELETE FROM provider_project_grants WHERE subject = 'bob'`).Error)
		}, approval.CodeAuthorityRevoked},
		"identity re-created": {func(f *fixture) {
			require.NoError(t, f.db.Exec(`UPDATE provider_project_grants SET incarnation = 'inc-8' WHERE subject = 'bob'`).Error)
		}, approval.CodeAuthorityRevoked},
		"only the destructive authority": {func(f *fixture) {
			require.NoError(t, f.db.Exec(`UPDATE provider_project_grants SET permission = ? WHERE subject = 'bob'`,
				stepapproval.AuthorityApproveDestructive).Error)
		}, approval.CodeAuthorityRevoked},
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t, "Upgrade")
			f.clock = t0.Add(time.Minute)
			f.approve(t, bob)
			f.clock = t0.Add(2 * time.Minute)
			tc.fault(f)
			r := f.commit(t)
			expectDecision(t, r, approval.Refuse, tc.code)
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
		"another step":      func(tm *approval.Terms) { tm.Subject.Ref = "other/1" },
		"another step with this operation's prefix": func(tm *approval.Terms) {
			tm.Subject.Ref = tm.Token + "-other/1"
		},
		"nothing shown":          func(tm *approval.Terms) { tm.Evidence.ShownDigest = "" },
		"malformed shown digest": func(tm *approval.Terms) { tm.Evidence.ShownDigest = "sha256:incorrect" },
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
			require.Equal(t, int64(1), f.count(t, `SELECT count(*) FROM provider_instance_operation_events`))
		})
	}

	t.Run("below floor", func(t *testing.T) {
		f := setup(t, "Upgrade")
		f.terms.Approvers.StepUpMaxAgeSeconds = 301
		expectDecision(t, f.commit(t), approval.Refuse, approval.CodeBelowFloor)
		f.requireNothingDispatched(t)
	})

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

	t.Run("expired terms approved by a signed-out approver leave it waiting", func(t *testing.T) {
		f := setup(t, "Upgrade")
		f.clock = t0.Add(time.Minute)
		f.approve(t, bob)
		f.clock = f.terms.Expiry.ExpiresAt.Add(time.Second)
		f.standing.stands[bob] = false
		r := f.commit(t)
		expectDecision(t, r, approval.Refuse, approval.CodeEnvelopeExpired)
		require.Nil(t, r.Dispatch)
		f.requireNothingDispatched(t)
		require.Equal(t, int64(1), f.count(t, `SELECT count(*) FROM provider_instance_operation_events`))
	})

	t.Run("the request deadline arrives during standing", func(t *testing.T) {
		deadline := t0.Add(10 * time.Minute)
		f := setupExpiring(t, "Upgrade", &deadline)
		f.clock = t0.Add(time.Minute)
		f.approve(t, bob)
		f.clock = deadline.Add(-time.Second)
		f.standing.advance = func() { f.clock = deadline }
		r := f.commit(t)
		expectDecision(t, r, approval.Refuse, approval.CodeEnvelopeExpired)
		require.Nil(t, r.Dispatch)
		require.Equal(t, opjournal.StateExpired, f.state(t))
		require.Equal(t, [][]Session{{bob}, {ada}}, f.standing.asked)
		require.Zero(t, f.count(t, `SELECT count(*) FROM provider_instance_operation_approvals WHERE consumed_at IS NOT NULL`))
		require.Zero(t, f.count(t, `SELECT count(*) FROM provider_instance_operation_dispatches`))
	})

	t.Run("no approval yet leaves the operation waiting", func(t *testing.T) {
		f := setup(t, "Upgrade")
		f.clock = t0.Add(2 * time.Minute)
		expectDecision(t, f.commit(t), approval.Refuse, approval.CodeNotApproved)
		f.requireNothingDispatched(t)
	})

	// The caller supplies the terms: terms that no approver approved are refused as before, but
	// never end the request.
	t.Run("terms nobody approved do not end the operation", func(t *testing.T) {
		f := setup(t, "Upgrade")
		f.clock = t0.Add(time.Minute)
		f.approve(t, bob)
		f.clock = t0.Add(2 * time.Minute)
		weak := f.terms
		weak.Approvers.Required, weak.Approvers.SelfRule = 2, approval.SelfNever
		r, err := f.c.Commit(context.Background(), "project-a", f.op.ID, weak, eff)
		require.NoError(t, err)
		expectDecision(t, r, approval.Refuse, approval.CodeInvalidEnvelope)
		f.requireNothingDispatched(t)
		f.clock = f.terms.Expiry.ExpiresAt.Add(time.Second)
		expired := f.terms
		expired.Version = 2
		r, err = f.c.Commit(context.Background(), "project-a", f.op.ID, expired, eff)
		require.NoError(t, err)
		expectDecision(t, r, approval.Refuse, approval.CodeEnvelopeExpired)
		f.requireNothingDispatched(t)
	})

	// The request's own wait for approval, journalled on the operation, ends it however long the
	// terms would let it wait.
	t.Run("the request's own deadline ends the operation", func(t *testing.T) {
		deadline := t0.Add(10 * time.Minute)
		f := setupExpiring(t, "Upgrade", &deadline)
		f.clock = t0.Add(time.Minute)
		f.approve(t, bob)
		f.clock = deadline
		// Ended without asking standing, so an outage cannot keep it occupying its instance.
		f.standing.err = errors.New("connection refused")
		expectDecision(t, f.commit(t), approval.Refuse, approval.CodeEnvelopeExpired)
		require.Equal(t, opjournal.StateExpired, f.state(t))
		require.Empty(t, f.standing.asked)
		require.Zero(t, f.count(t, `SELECT count(*) FROM provider_instance_operation_dispatches`))
		expectDecision(t, f.commit(t), approval.Refuse, approval.CodeEnvelopeExpired)

		// A commit that reaches the deadline while it writes its dispatch is rolled back.
		g := setupExpiring(t, "Upgrade", &deadline)
		g.clock = t0.Add(time.Minute)
		g.approve(t, bob)
		g.clock = deadline.Add(-time.Microsecond)
		g.c.written = func() { g.clock = deadline }
		expectDecision(t, g.commit(t), approval.Refuse, approval.CodeAuthorityUnavailable)
		g.requireNothingDispatched(t)

		// Control: just before the deadline it admits.
		g.c.written = nil
		g.clock = deadline.Add(-time.Microsecond)
		expectDecision(t, g.commit(t), approval.Admit, "")
	})

	// Terms approved only by a sign-in without the authority are not terms anyone eligible
	// approved: they never end the request, while the same terms approved by an eligible
	// approver do.
	t.Run("terms approved only by the ineligible do not end the operation", func(t *testing.T) {
		f := setup(t, "Upgrade")
		other := f.terms
		other.Version = 2
		digest, err := approval.Digest(other)
		require.NoError(t, err)
		f.clock = t0.Add(time.Minute)
		stepUp := f.clock.Add(-30 * time.Second)
		require.NoError(t, f.c.Approve(context.Background(), "project-a", f.op.ID,
			Approval{Approver: cy, TermsDigest: digest, StepUpAt: &stepUp}))
		f.clock = other.Expiry.ExpiresAt.Add(time.Second)
		r, err := f.c.Commit(context.Background(), "project-a", f.op.ID, other, eff)
		require.NoError(t, err)
		expectDecision(t, r, approval.Refuse, approval.CodeEnvelopeExpired)
		f.requireNothingDispatched(t)

		f.clock = t0.Add(time.Minute)
		require.NoError(t, f.c.Approve(context.Background(), "project-a", f.op.ID,
			Approval{Approver: bob, TermsDigest: digest, StepUpAt: &stepUp}))
		f.clock = other.Expiry.ExpiresAt.Add(time.Second)
		r, err = f.c.Commit(context.Background(), "project-a", f.op.ID, other, eff)
		require.NoError(t, err)
		expectDecision(t, r, approval.Refuse, approval.CodeEnvelopeExpired)
		require.Equal(t, opjournal.StateExpired, f.state(t))
	})
}

const zeros = "0000000000000000000000000000000000000000000000000000000000000000"

func TestFleetPGCommitSignedOutApproverCannotExpireOperation(t *testing.T) {
	f := setup(t, "Upgrade")
	f.clock = t0.Add(time.Minute)
	f.approve(t, bob)
	// Bob still holds the grant for these exact terms, but his approving session has ended.
	f.standing.stands[bob] = false
	f.clock = f.terms.Expiry.ExpiresAt
	r := f.commit(t)
	expectDecision(t, r, approval.Refuse, approval.CodeEnvelopeExpired)
	require.Nil(t, r.Dispatch)
	require.Equal(t, [][]Session{{bob}, {ada}}, f.standing.asked)
	f.requireNothingDispatched(t)
}

func TestFleetPGCommitRequestExpiresDuringStanding(t *testing.T) {
	deadline := t0.Add(10 * time.Minute)
	f := setupExpiring(t, "Upgrade", &deadline)
	f.clock = t0.Add(time.Minute)
	f.approve(t, bob)
	f.clock = deadline.Add(-time.Second)
	f.standing.advance = func() { f.clock = deadline }

	r := f.commit(t)
	expectDecision(t, r, approval.Refuse, approval.CodeEnvelopeExpired)
	require.Nil(t, r.Dispatch)
	require.Equal(t, [][]Session{{bob}, {ada}}, f.standing.asked)
	require.Equal(t, opjournal.StateExpired, f.state(t))
	require.Zero(t, f.count(t, `SELECT count(*) FROM provider_instance_operation_dispatches`))
	require.Zero(t, f.count(t, `SELECT count(*) FROM provider_instance_operation_approvals WHERE consumed_at IS NOT NULL`))
	events, err := f.journal.Events(context.Background(), f.op.Project, f.op.Instance, 0, 10)
	require.NoError(t, err)
	require.Len(t, events, 2)
	require.Equal(t, opjournal.StateRequested, events[0].Type)
	require.Equal(t, opjournal.StateExpired, events[1].Type)
}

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
	// A grant under another issuer is not an eligible approver of this provider's.
	grant(t, f.db, Session{Issuer: "https://other.example", Subject: "eve", Incarnation: "inc-5", Sid: "sid-5"},
		stepapproval.AuthorityApprove)
	selfApprove(t, f)
	expectDecision(t, f.commit(t), approval.Admit, "")

	f = setup(t, "Upgrade")
	grant(t, f.db, ada, stepapproval.AuthorityApprove)
	selfApprove(t, f)
	expectDecision(t, f.commit(t), approval.Refuse, approval.CodeNotApproved)
	f.requireNothingDispatched(t)

	// Before the cooling-off, or without the typed confirmation, a sole administrator's own
	// approval does not count.
	for name, edit := range map[string]func(*Approval){
		"before the cooling-off": func(a *Approval) {},
		"wrong confirmation":     func(a *Approval) { a.Confirmation = "yes" },
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t, "Upgrade")
			require.NoError(t, f.db.Exec(`DELETE FROM provider_project_grants`).Error)
			grant(t, f.db, ada, stepapproval.AuthorityApprove)
			f.clock = t0.Add(approval.CoolingOff + time.Minute)
			if name == "before the cooling-off" {
				f.clock = t0.Add(approval.CoolingOff - time.Minute)
			}
			stepUp := f.clock.Add(-30 * time.Second)
			a := Approval{Approver: ada, TermsDigest: f.digest, StepUpAt: &stepUp, SelfApproved: true,
				Confirmation: approval.ExpectedConfirmation(f.terms)}
			edit(&a)
			require.NoError(t, f.c.Approve(context.Background(), "project-a", f.op.ID, a))
			f.clock = f.clock.Add(time.Minute)
			expectDecision(t, f.commit(t), approval.Refuse, approval.CodeNotApproved)
			f.requireNothingDispatched(t)
		})
	}
}

// A destructive step needs two approvers holding the destructive authority, neither of them the
// requester, even a sole administrator after the cooling-off.
func TestFleetPGCommitDestructiveNeedsTwo(t *testing.T) {
	approveAll := func(t *testing.T, f *fixture, who ...Session) {
		for _, s := range who {
			grant(t, f.db, s, stepapproval.AuthorityApproveDestructive)
			f.approve(t, s)
		}
		f.clock = f.clock.Add(time.Minute)
	}
	f := setup(t, "Teardown")
	f.clock = t0.Add(time.Minute)
	approveAll(t, f, bob)
	expectDecision(t, f.commit(t), approval.Refuse, approval.CodeNotApproved)
	f.requireNothingDispatched(t)

	// The routine authority is not the destructive one: bob holds only the routine grant here.
	f = setup(t, "Teardown")
	f.clock = t0.Add(time.Minute)
	grant(t, f.db, cy, stepapproval.AuthorityApproveDestructive)
	f.approve(t, bob)
	f.approve(t, cy)
	f.clock = f.clock.Add(time.Minute)
	expectDecision(t, f.commit(t), approval.Refuse, approval.CodeAuthorityRevoked)
	f.requireNothingDispatched(t)

	// Two approvers holding the destructive authority, bob and cy, admit.
	f = setup(t, "Teardown")
	f.clock = t0.Add(time.Minute)
	approveAll(t, f, bob, cy)
	r := f.commit(t)
	expectDecision(t, r, approval.Admit, "")
	var record struct{ Approvers []struct{ Subject string } }
	require.NoError(t, json.Unmarshal(r.Dispatch.Record, &record))
	require.Len(t, record.Approvers, 2)

	// The requester never counts towards a destructive step.
	f = setup(t, "Teardown")
	require.NoError(t, f.db.Exec(`DELETE FROM provider_project_grants`).Error)
	grant(t, f.db, ada, stepapproval.AuthorityApproveDestructive)
	grant(t, f.db, bob, stepapproval.AuthorityApproveDestructive)
	f.clock = t0.Add(approval.CoolingOff + time.Minute)
	stepUp := f.clock.Add(-30 * time.Second)
	require.NoError(t, f.c.Approve(context.Background(), "project-a", f.op.ID, Approval{Approver: ada,
		TermsDigest: f.digest, StepUpAt: &stepUp, SelfApproved: true, Confirmation: approval.ExpectedConfirmation(f.terms)}))
	f.approve(t, bob)
	f.clock = f.clock.Add(time.Minute)
	expectDecision(t, f.commit(t), approval.Refuse, approval.CodeNotApproved)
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
	// Another issuer's sign-in is refused, as is every approval by a committer with no issuer.
	foreign := Session{Issuer: "https://other.example", Subject: "bob", Incarnation: "inc-7", Sid: "sid-9"}
	require.ErrorIs(t, f.c.Approve(ctx, "project-a", f.op.ID, Approval{Approver: foreign, TermsDigest: f.digest}), ErrInvalid)
	require.ErrorIs(t, New(f.db, "", f.standing).Approve(ctx, "project-a", f.op.ID, Approval{Approver: bob, TermsDigest: f.digest}), ErrInvalid)
	require.ErrorIs(t, New(f.db, issuer, nil).Approve(ctx, "project-a", f.op.ID, Approval{Approver: bob, TermsDigest: f.digest}), ErrInvalid)
	// Idempotent per approver session and terms.
	f.approve(t, bob)
	f.approve(t, bob)
	require.Equal(t, int64(1), f.count(t, `SELECT count(*) FROM provider_instance_operation_approvals`))
	// The same sign-in approving the same terms differently is refused, not dropped.
	fresher := f.clock.Add(-time.Second)
	require.ErrorIs(t, f.c.Approve(ctx, "project-a", f.op.ID, Approval{Approver: bob, TermsDigest: f.digest, StepUpAt: &fresher}),
		ErrAlreadyApproved)
	stepUp := f.clock.Add(-30 * time.Second)
	require.ErrorIs(t, f.c.Approve(ctx, "project-a", f.op.ID, Approval{Approver: bob, TermsDigest: f.digest, StepUpAt: &stepUp,
		Confirmation: "x"}), ErrAlreadyApproved)
	require.ErrorIs(t, f.c.Approve(ctx, "project-a", f.op.ID, Approval{Approver: bob, TermsDigest: f.digest, StepUpAt: &stepUp,
		SelfApproved: true}), ErrAlreadyApproved)
	require.Equal(t, int64(1), f.count(t, `SELECT count(*) FROM provider_instance_operation_approvals`))
	var stored approvalRow
	require.NoError(t, f.db.Raw(`SELECT at, step_up_at, self_approved, confirmation FROM provider_instance_operation_approvals`).Scan(&stored).Error)
	require.False(t, stored.SelfApproved)
	require.Empty(t, stored.Confirmation)
	require.True(t, stored.At.Equal(f.clock))
	require.NotNil(t, stored.StepUpAt)
	require.True(t, stored.StepUpAt.Equal(stepUp))
}

func TestFleetPGCancelledCommitKeepsTheRevokedCode(t *testing.T) {
	for _, duringCommit := range []bool{false, true} {
		t.Run(fmt.Sprintf("during_commit=%t", duringCommit), func(t *testing.T) {
			f := setup(t, "Upgrade")
			f.clock = t0.Add(time.Minute)
			f.approve(t, bob)
			f.clock = t0.Add(2 * time.Minute)
			cancel := func() {
				_, err := f.journal.Transition(t.Context(), opjournal.Change{Project: "project-a", Operation: f.op.ID,
					From: opjournal.StateRequested, To: opjournal.StateCancelled, Actor: ada})
				require.NoError(t, err)
			}
			if duringCommit {
				f.c.asked = cancel
			} else {
				cancel()
			}
			r := f.commit(t)
			expectDecision(t, r, approval.Refuse, approval.CodeEnvelopeRevoked)
			require.Nil(t, r.Dispatch)
			require.Equal(t, opjournal.StateCancelled, f.state(t))
			require.Equal(t, int64(2), f.count(t, `SELECT count(*) FROM provider_instance_operation_events`))
			require.Zero(t, f.count(t, `SELECT count(*) FROM provider_instance_operation_approvals WHERE consumed_at IS NOT NULL`))
			require.Zero(t, f.count(t, `SELECT count(*) FROM provider_instance_operation_dispatches`))
		})
	}
}

// A committer bound to the provider's issuer decides only on its sign-ins: an approval written
// under another issuer is not asked about and not counted, and a request made under another
// issuer, or a committer with no issuer or no standing client, is refused.
func TestFleetPGCommitIsBoundToOneIssuer(t *testing.T) {
	f := setup(t, "Upgrade")
	f.clock = t0.Add(time.Minute)
	f.approve(t, bob)
	foreign := Session{Issuer: "https://other.example", Subject: "dee", Incarnation: "inc-4", Sid: "sid-4"}
	grant(t, f.db, foreign, stepapproval.AuthorityApprove)
	require.NoError(t, f.db.Exec(`INSERT INTO provider_instance_operation_approvals (operation_id, terms_digest, approver_issuer,
		approver_subject, approver_incarnation, approver_sid, step_up_at, at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		f.op.ID, f.digest, foreign.Issuer, foreign.Subject, foreign.Incarnation, foreign.Sid, f.clock.Add(-time.Second), f.clock).Error)
	f.standing.stands[foreign] = true
	f.clock = t0.Add(2 * time.Minute)

	for name, c := range map[string]*Committer{
		"another issuer": New(f.db, "https://other.example", f.standing),
		"no issuer":      New(f.db, "", f.standing),
		"no standing":    New(f.db, issuer, nil),
	} {
		c.now = func() time.Time { return f.clock }
		r, err := c.Commit(context.Background(), "project-a", f.op.ID, f.terms, eff)
		require.NoError(t, err, name)
		expectDecision(t, r, approval.Refuse, approval.CodeAuthorityUnavailable)
		f.requireNothingDispatched(t)
	}
	require.Empty(t, f.standing.asked)

	r := f.commit(t)
	expectDecision(t, r, approval.Admit, "")
	require.Equal(t, [][]Session{{bob}, {ada}}, f.standing.asked, "the foreign approval was not asked about")
	require.Equal(t, int64(1), f.count(t, `SELECT count(*) FROM provider_instance_operation_approvals WHERE consumed_at IS NOT NULL`))
}

// What is recorded and consumed is what the step rule counted under the effective settings, not
// every approval core alone would let stand.
func TestFleetPGCommitCountsUnderTheEffectiveSettings(t *testing.T) {
	f := setup(t, "Upgrade")
	grant(t, f.db, cy, stepapproval.AuthorityApprove)
	f.clock = t0.Add(time.Minute)
	f.approve(t, bob)
	f.clock = t0.Add(20 * time.Minute)
	f.approve(t, cy)
	f.clock = t0.Add(21 * time.Minute)
	tight := settings.Resolve(nil, map[string]string{"approvalExpiry": "10m"})
	r, err := f.c.Commit(context.Background(), "project-a", f.op.ID, f.terms, tight)
	require.NoError(t, err)
	expectDecision(t, r, approval.Admit, "")
	var record struct{ Approvers []struct{ Subject string } }
	require.NoError(t, json.Unmarshal(r.Dispatch.Record, &record))
	require.Len(t, record.Approvers, 1)
	require.Equal(t, "cy", record.Approvers[0].Subject)
	var consumed []string
	require.NoError(t, f.db.Raw(`SELECT approver_subject FROM provider_instance_operation_approvals
		WHERE consumed_at IS NOT NULL`).Scan(&consumed).Error)
	require.Equal(t, []string{"cy"}, consumed)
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
	refusedSQL(t, g.db, "not permitted", `TRUNCATE provider_instance_operation_dispatches CASCADE`)
	refusedSQL(t, g.db, "not REQUESTED", `INSERT INTO provider_instance_operation_approvals (operation_id, terms_digest,
		approver_issuer, approver_subject, approver_incarnation, approver_sid, at) VALUES (?, ?, 'i', 's', 'n', 'd', now())`,
		g.op.ID, g.digest)
}

func TestFleetPGCommitRollsBackWhenCountedApprovalUpdateIsSuppressed(t *testing.T) {
	f := setup(t, "Teardown")
	f.clock = t0.Add(time.Minute)
	for _, s := range []Session{bob, cy} {
		grant(t, f.db, s, stepapproval.AuthorityApproveDestructive)
		f.approve(t, s)
	}
	f.clock = t0.Add(2 * time.Minute)

	// Suppress the second counted row's update. Returning NULL from a BEFORE trigger gives
	// the caller zero affected rows after it has already consumed Bob's approval.
	require.NoError(t, f.db.Exec(`CREATE FUNCTION suppress_approval_consumption() RETURNS trigger
		LANGUAGE plpgsql AS $$ BEGIN RETURN NULL; END; $$`).Error)
	require.NoError(t, f.db.Exec(`CREATE TRIGGER suppress_approval_consumption BEFORE UPDATE OF consumed_at
		ON provider_instance_operation_approvals FOR EACH ROW WHEN (OLD.approver_subject = 'cy')
		EXECUTE FUNCTION suppress_approval_consumption()`).Error)

	r, err := f.c.Commit(context.Background(), f.op.Project, f.op.ID, f.terms, eff)
	require.ErrorContains(t, err, "consuming the approval by cy/sid-3 touched 0 rows")
	require.Nil(t, r.Dispatch)
	f.requireNothingDispatched(t)

	// With the fault removed, the same request can still use both approvals.
	require.NoError(t, f.db.Exec(`DROP TRIGGER suppress_approval_consumption ON provider_instance_operation_approvals`).Error)
	expectDecision(t, f.commit(t), approval.Admit, "")
	require.Equal(t, int64(2), f.count(t, `SELECT count(*) FROM provider_instance_operation_approvals WHERE consumed_at IS NOT NULL`))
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

// Two approvals the decision cannot tell apart (one subject and session, two incarnations) refuse:
// neither lends the other its standing.
func TestFleetPGCommitRefusesIndistinctApprovers(t *testing.T) {
	f := setup(t, "Upgrade")
	f.clock = t0.Add(time.Minute)
	f.approve(t, bob)
	twin := Session{Issuer: issuer, Subject: bob.Subject, Incarnation: "inc-1", Sid: bob.Sid}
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

	// Control: a clock that only reaches the last instant before the deadline commits.
	f.clock = t0.Add(3 * time.Minute)
	f.c.written = func() { f.clock = f.clock.Add(f.c.answerLife - time.Microsecond) }
	expectDecision(t, f.commit(t), approval.Admit, "")
}

func TestFleetPGCommitTightenedApprovalExpiresWhileWriting(t *testing.T) {
	journalDeadline := t0.Add(time.Hour)
	f := setupExpiring(t, "Upgrade", &journalDeadline)
	f.clock = t0.Add(time.Minute)
	f.approve(t, bob)
	tight := settings.Resolve(nil, map[string]string{"approvalExpiry": "10m"})
	deadline := f.clock.Add(10 * time.Minute)
	before := deadline.Add(-time.Second)
	f.clock = before
	f.c.written = func() { f.clock = deadline }

	r, err := f.c.Commit(context.Background(), f.op.Project, f.op.ID, f.terms, tight)
	require.NoError(t, err)
	expectDecision(t, r, approval.Refuse, approval.CodeAuthorityUnavailable)
	require.Nil(t, r.Dispatch)
	require.Equal(t, deadline, f.clock, "the dispatch reached the write hook")
	f.requireNothingDispatched(t)

	// The same dispatch commits if the approval is still live at the end of the write.
	f.clock = before
	f.c.written = func() { f.clock = deadline.Add(-time.Microsecond) }
	r, err = f.c.Commit(context.Background(), f.op.Project, f.op.ID, f.terms, tight)
	require.NoError(t, err)
	expectDecision(t, r, approval.Admit, "")
	require.Equal(t, deadline, r.Decision.Deadline)
}

func TestFleetPGApprovalIsStampedAfterTheOperationLock(t *testing.T) {
	f := setup(t, "Upgrade")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	locker := f.env.ConnectArea(t, "fleet").WithContext(ctx).Begin()
	require.NoError(t, locker.Error)
	defer locker.Rollback()
	_, err := f.journal.LockIn(locker, "project-a", f.op.ID)
	require.NoError(t, err)

	var clock atomic.Int64
	clock.Store(t0.UnixNano())
	c := f.committer(f.env.ConnectArea(t, "fleet"))
	c.now = func() time.Time { return time.Unix(0, clock.Load()).UTC() }
	done := make(chan error, 1)
	go func() {
		done <- c.Approve(ctx, "project-a", f.op.ID, Approval{Approver: bob, TermsDigest: f.digest})
	}()
	require.Eventually(t, func() bool {
		var waiting int64
		err := f.db.Raw(`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database()
			AND wait_event_type = 'Lock'`).Scan(&waiting).Error
		return err == nil && waiting == 1
	}, 5*time.Second, 10*time.Millisecond)
	want := t0.Add(time.Minute)
	clock.Store(want.UnixNano())
	require.NoError(t, locker.Commit().Error)
	require.NoError(t, <-done)
	var stored approvalRow
	require.NoError(t, f.db.Raw(`SELECT at FROM provider_instance_operation_approvals`).Scan(&stored).Error)
	require.True(t, stored.At.Equal(want), "stored approval time %s, want %s", stored.At, want)
}

func TestFleetPGSoleAdminUsesTheLockedGrantSet(t *testing.T) {
	f := setup(t, "Upgrade")
	require.NoError(t, f.db.Exec(`DELETE FROM provider_project_grants`).Error)
	grant(t, f.db, ada, stepapproval.AuthorityApprove)
	f.clock = t0.Add(approval.CoolingOff + time.Minute)
	stepUp := f.clock.Add(-30 * time.Second)
	require.NoError(t, f.c.Approve(t.Context(), "project-a", f.op.ID, Approval{
		Approver: ada, TermsDigest: f.digest, StepUpAt: &stepUp, SelfApproved: true,
		Confirmation: approval.ExpectedConfirmation(f.terms),
	}))
	f.clock = f.clock.Add(time.Minute)

	locked, resume := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	// The first clock read after standing occurs immediately after readGrants under the lock.
	f.c.asked = func() {
		pause := sync.OnceFunc(func() {
			close(locked)
			select {
			case <-resume:
			case <-ctx.Done():
			}
		})
		f.c.now = func() time.Time { pause(); return f.clock }
	}
	type outcome struct {
		result Result
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		r, err := f.c.Commit(ctx, "project-a", f.op.ID, f.terms, eff)
		done <- outcome{r, err}
	}()
	select {
	case <-locked:
	case early := <-done:
		t.Fatalf("commit returned before reading grants: %+v", early)
	case <-ctx.Done():
		t.Fatal("commit did not reach the locked grant read")
	}
	grant(t, f.env.ConnectArea(t, "fleet").WithContext(ctx), cy, stepapproval.AuthorityApprove)
	release()
	got := <-done
	require.NoError(t, got.err)
	expectDecision(t, got.result, approval.Admit, "")
	require.Equal(t, int64(2), f.count(t, `SELECT count(*) FROM provider_project_grants`))
	require.Equal(t, opjournal.StateDispatched, f.state(t))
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

// oneQuestionEach refuses, as the provider's standing client does, more sessions than it can ask
// about in time.
type oneQuestionEach struct{ *fake }

func (s oneQuestionEach) SessionStanding(ctx context.Context, sessions []Session) ([]SessionStanding, error) {
	if len(sessions) > MaxSessions {
		return nil, errors.New("invalid standing request")
	}
	return s.fake.SessionStanding(ctx, sessions)
}

// One approver who approved from many sign-ins cannot keep another's approval from counting.
func TestFleetPGCommitManySignInsOfOneApprover(t *testing.T) {
	f := setup(t, "Upgrade")
	grant(t, f.db, cy, stepapproval.AuthorityApprove)
	for i := range 17 {
		f.clock = t0.Add(time.Duration(i+1) * time.Second)
		again := bob
		again.Sid = "again-" + strconv.Itoa(i)
		f.approve(t, again) // signed out since: only cy still stands
	}
	f.approve(t, cy)
	f.clock = t0.Add(time.Minute)
	f.c.standing = oneQuestionEach{f.standing}
	expectDecision(t, f.commit(t), approval.Admit, "")
}

// Nor can many approvers: standing is asked in as many questions as it takes.
func TestFleetPGCommitManyApprovers(t *testing.T) {
	f := setup(t, "Upgrade")
	grant(t, f.db, cy, stepapproval.AuthorityApprove)
	for i := range 40 {
		other := bob
		other.Subject = "a-" + strconv.Itoa(i) // before cy in every order
		f.approve(t, other)
	}
	f.approve(t, cy)
	f.c.standing = oneQuestionEach{f.standing}
	expectDecision(t, f.commit(t), approval.Admit, "")
}
