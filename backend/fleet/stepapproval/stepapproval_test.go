// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package stepapproval

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/approval"
	"github.com/devicechain-io/dc-microservice/control"

	"github.com/devicechain-io/dc-fleet/settings"
)

var t0 = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

func step(a Action) Step {
	return Step{Project: "project-a", Token: "env-1", Version: 1, Operation: "op-1", Ordinal: 1, Action: a,
		Instance: "instance/uid-1", PlanDigest: "sha256:aa", ShownDigest: "sha256:bb",
		Requester: "ada@example.com", RequestedAt: t0}
}

func approved(t *testing.T, s Step, eff settings.Effective, approvals ...approval.Approval) approval.Envelope {
	t.Helper()
	terms, err := Terms(s, eff)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := approval.Digest(terms)
	if err != nil {
		t.Fatal(err)
	}
	for i := range approvals {
		approvals[i].TermsDigest = digest
	}
	return approval.Envelope{Terms: terms, State: approval.StateApproved, Approvals: approvals}
}

func by(principal string, d time.Duration) approval.Approval {
	stepUp := t0.Add(d - 30*time.Second)
	return approval.Approval{Principal: principal, Class: approval.ProposerPerson, Sid: "sid-" + principal,
		StepUpAt: &stepUp, At: t0.Add(d)}
}

func answers(env approval.Envelope, eligible int, lease time.Time) approval.Answers {
	a := approval.Answers{Approvers: map[approval.ApproverKey]approval.Truth{}, Grantee: approval.Yes,
		EligibleApprovers: &eligible, LeaseDeadline: lease}
	for _, ap := range env.Approvals {
		a.Approvers[approval.ApproverKey{Principal: ap.Principal, Sid: ap.Sid}] = approval.Yes
	}
	return a
}

func expect(t *testing.T, d approval.Decision, outcome approval.Outcome, code approval.Code) {
	t.Helper()
	if d.Outcome != outcome || d.Code != code {
		t.Fatalf("got %s/%s (%s), want %s/%s", d.Outcome, d.Code, d.Detail, outcome, code)
	}
}

// The settings ceilings are core/approval's executor-step floors: a setting can tighten the step
// rule and never loosen it.
func TestSettingsCeilingsAreTheCoreFloors(t *testing.T) {
	for _, s := range settings.Specs() {
		switch s.Key {
		case settings.ApprovalExpiry:
			if s.Ceiling != approval.ExecutorStepApprovalLife {
				t.Fatalf("approvalExpiry ceiling %s, core %s", s.Ceiling, approval.ExecutorStepApprovalLife)
			}
		case settings.StepUpMaxAge:
			if s.Ceiling != approval.ExecutorStepStepUpMaxAge {
				t.Fatalf("stepUpMaxAge ceiling %s, core %s", s.Ceiling, approval.ExecutorStepStepUpMaxAge)
			}
		}
	}
}

func TestTermsRoutineAndDestructive(t *testing.T) {
	eff := settings.Resolve(nil, nil)
	r, err := Terms(step(ActionUpgrade), eff)
	if err != nil {
		t.Fatal(err)
	}
	if r.Approvers.Required != 1 || r.Approvers.SelfRule != approval.SelfSoleAdminCoolingOff ||
		r.Approvers.Authorities[0] != AuthorityApprove || r.Impact != approval.ImpactRoutine ||
		r.Approvers.StepUpMaxAgeSeconds != 300 || r.Bounds.Kinds[0] != "instance.Upgrade" ||
		r.Subject.Ref != "op-1/1" || r.Scope.Target.Ref != "instance/uid-1" {
		t.Fatalf("routine terms %+v", r)
	}
	if !r.Expiry.ApproveBy.Equal(t0.Add(24*time.Hour)) || !r.Expiry.ExpiresAt.Equal(t0.Add(24*time.Hour+30*time.Minute)) {
		t.Fatalf("routine expiry %+v", r.Expiry)
	}
	for _, a := range []Action{ActionTeardown, ActionRestore} {
		d, err := Terms(step(a), eff)
		if err != nil {
			t.Fatal(err)
		}
		if d.Approvers.Required != 2 || d.Approvers.SelfRule != approval.SelfNever ||
			d.Approvers.Authorities[0] != AuthorityApproveDestructive || d.Impact != approval.ImpactDestructive {
			t.Fatalf("%s terms %+v", a, d.Approvers)
		}
	}
	for _, a := range []Action{ActionBootstrap, ActionAreaChange} {
		if d, err := Terms(step(a), eff); err != nil || d.Impact != approval.ImpactRoutine {
			t.Fatalf("%s: %v %v", a, d.Impact, err)
		}
	}
}

func TestTermsRefusals(t *testing.T) {
	eff := settings.Resolve(nil, nil)
	for name, edit := range map[string]func(*Step){
		"unknown action":  func(s *Step) { s.Action = "Scale" },
		"no operation":    func(s *Step) { s.Operation = "" },
		"zero ordinal":    func(s *Step) { s.Ordinal = 0 },
		"no instance":     func(s *Step) { s.Instance = "" },
		"no plan digest":  func(s *Step) { s.PlanDigest = "" },
		"no requester":    func(s *Step) { s.Requester = "" },
		"no request time": func(s *Step) { s.RequestedAt = time.Time{} },
	} {
		s := step(ActionUpgrade)
		edit(&s)
		if _, err := Terms(s, eff); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// A project's stricter settings reach the terms and the evaluation.
func TestProjectSettingsTighten(t *testing.T) {
	eff := settings.Resolve(nil, map[string]string{"stepUpMaxAge": "1m", "approvalExpiry": "10m"})
	terms, err := Terms(step(ActionUpgrade), eff)
	if err != nil {
		t.Fatal(err)
	}
	if terms.Approvers.StepUpMaxAgeSeconds != 60 {
		t.Fatalf("step-up %d", terms.Approvers.StepUpMaxAgeSeconds)
	}
	env := approved(t, step(ActionUpgrade), eff, by("bob@example.com", 2*time.Minute))
	now := t0.Add(5 * time.Minute)
	d := Evaluate(env, "instance/uid-1", answers(env, 2, now.Add(time.Hour)), eff, now)
	expect(t, d, approval.Admit, "")
	if want := t0.Add(12 * time.Minute); !d.Deadline.Equal(want) {
		t.Fatalf("deadline %s, want the project's approval life %s", d.Deadline, want)
	}
	late := t0.Add(12 * time.Minute)
	expect(t, Evaluate(env, "instance/uid-1", answers(env, 2, late.Add(time.Hour)), eff, late), approval.Refuse, approval.CodeNotApproved)
	// Under the default settings the same approval still stands.
	def := settings.Resolve(nil, nil)
	env = approved(t, step(ActionUpgrade), def, by("bob@example.com", 2*time.Minute))
	expect(t, Evaluate(env, "instance/uid-1", answers(env, 2, late.Add(time.Hour)), def, late), approval.Admit, "")
}

// The requester is excluded; a sole administrator may approve their own routine step after the
// cooling-off, and never once a second eligible approver exists.
func TestIndependentApproverAndTheSoleAdminPath(t *testing.T) {
	eff := settings.Resolve(nil, nil)
	now := t0.Add(approval.CoolingOff + 5*time.Minute)

	env := approved(t, step(ActionUpgrade), eff, by("bob@example.com", approval.CoolingOff))
	expect(t, Evaluate(env, "instance/uid-1", answers(env, 2, now.Add(time.Minute)), eff, now), approval.Admit, "")

	own := by("ada@example.com", approval.CoolingOff)
	env = approved(t, step(ActionUpgrade), eff, own)
	expect(t, Evaluate(env, "instance/uid-1", answers(env, 1, now.Add(time.Minute)), eff, now), approval.Refuse, approval.CodeNotApproved)

	own.SelfApproved, own.Confirmation = true, approval.ExpectedConfirmation(env.Terms)
	if own.Confirmation != "1 instance.Upgrade" {
		t.Fatalf("confirmation %q", own.Confirmation)
	}
	env = approved(t, step(ActionUpgrade), eff, own)
	expect(t, Evaluate(env, "instance/uid-1", answers(env, 1, now.Add(time.Minute)), eff, now), approval.Admit, "")
	expect(t, Evaluate(env, "instance/uid-1", answers(env, 2, now.Add(time.Minute)), eff, now), approval.Refuse, approval.CodeNotApproved)

	early := by("ada@example.com", approval.CoolingOff-time.Minute)
	early.SelfApproved, early.Confirmation = true, own.Confirmation
	env = approved(t, step(ActionUpgrade), eff, early)
	soon := t0.Add(approval.CoolingOff)
	expect(t, Evaluate(env, "instance/uid-1", answers(env, 1, soon.Add(time.Minute)), eff, soon), approval.Refuse, approval.CodeNotApproved)

	// A destructive step is never self-approved, and needs two people.
	own.Confirmation = "1 instance.Teardown"
	env = approved(t, step(ActionTeardown), eff, own, by("bob@example.com", approval.CoolingOff))
	expect(t, Evaluate(env, "instance/uid-1", answers(env, 1, now.Add(time.Minute)), eff, now), approval.Refuse, approval.CodeNotApproved)
	env = approved(t, step(ActionTeardown), eff, by("cy@example.com", approval.CoolingOff), by("bob@example.com", approval.CoolingOff))
	expect(t, Evaluate(env, "instance/uid-1", answers(env, 3, now.Add(time.Minute)), eff, now), approval.Admit, "")
}

func TestEvaluateRefusesOtherEnvelopes(t *testing.T) {
	eff := settings.Resolve(nil, nil)
	env := approved(t, step(ActionUpgrade), eff, by("bob@example.com", time.Minute))
	now := t0.Add(2 * time.Minute)
	expect(t, Evaluate(env, "instance/uid-2", answers(env, 2, now.Add(time.Minute)), eff, now), approval.Refuse, approval.CodeOutsideEnvelope)
	other := env
	other.Terms.Area = "device-management"
	expect(t, Evaluate(other, "instance/uid-1", answers(env, 2, now.Add(time.Minute)), eff, now), approval.Refuse, approval.CodeInvalidEnvelope)
	other = env
	other.Terms.Kind = approval.KindFleetOperation
	expect(t, Evaluate(other, "instance/uid-1", answers(env, 2, now.Add(time.Minute)), eff, now), approval.Refuse, approval.CodeInvalidEnvelope)
	other = env
	other.Terms.Bounds.Kinds = []string{"instance.Upgrade", "instance.Teardown"}
	expect(t, Evaluate(other, "instance/uid-1", answers(env, 2, now.Add(time.Minute)), eff, now), approval.Refuse, approval.CodeInvalidEnvelope)
}

// A digest-valid envelope that claims a weaker rule than its action's is refused: the rule, not
// the envelope, decides impact, approvers and scope.
func TestEvaluateRefusesAWeakerRuleThanTheAction(t *testing.T) {
	eff := settings.Resolve(nil, nil)
	now := t0.Add(approval.CoolingOff + 5*time.Minute)
	own := by("ada@example.com", approval.CoolingOff)
	own.SelfApproved, own.Confirmation = true, "1 instance.Teardown"
	restamp := func(env approval.Envelope) approval.Envelope {
		d, err := approval.Digest(env.Terms)
		if err != nil {
			t.Fatal(err)
		}
		for i := range env.Approvals {
			env.Approvals[i].TermsDigest = d
		}
		return env
	}
	// Teardown terms rewritten as routine, sole-admin self-approvable: core alone would admit.
	routine := approved(t, step(ActionUpgrade), eff, own)
	routine.Terms.Bounds.Kinds = []string{"instance.Teardown"}
	routine = restamp(routine)
	if d := approval.Evaluate(routine, approval.Request{EffectKind: "instance.Teardown", OriginClass: "MANUAL",
		Lines: 1, Targets: []string{"instance/uid-1"}, OpenOperations: 1}, answers(routine, 1, now.Add(time.Minute)), now); d.Outcome != approval.Admit {
		t.Fatalf("precondition: core should admit the forged terms, got %s/%s (%s)", d.Outcome, d.Code, d.Detail)
	}
	expect(t, Evaluate(routine, "instance/uid-1", answers(routine, 1, now.Add(time.Minute)), eff, now), approval.Refuse, approval.CodeInvalidEnvelope)

	for name, edit := range map[string]func(*approval.Terms){
		"unknown action":  func(tm *approval.Terms) { tm.Bounds.Kinds = []string{"instance.Scale"} },
		"lower-case kind": func(tm *approval.Terms) { tm.Bounds.Kinds = []string{"instance.upgrade"} },
		"wrong authority": func(tm *approval.Terms) { tm.Approvers.Authorities = []string{"operations:read"} },
		"never self":      func(tm *approval.Terms) { tm.Approvers.SelfRule = approval.SelfNever },
		"two required": func(tm *approval.Terms) {
			tm.Approvers.Required, tm.Approvers.SelfRule = 2, approval.SelfNever
		},
		"destructive": func(tm *approval.Terms) {
			tm.Impact, tm.Approvers.Required, tm.Approvers.SelfRule = approval.ImpactDestructive, 2, approval.SelfNever
		},
		"schedule origin": func(tm *approval.Terms) { tm.OriginClassMax = control.ClassSchedule },
		"two members": func(tm *approval.Terms) {
			tm.Scope.Target = approval.Target{Kind: approval.TargetList, Ref: "list-1", Members: []string{"instance/uid-1", "instance/uid-2"}}
			tm.Scope.Count = 2
		},
		"list of one": func(tm *approval.Terms) {
			tm.Scope.Target = approval.Target{Kind: approval.TargetList, Ref: "list-1", Members: []string{"instance/uid-1"}}
		},
		"no kind prefix": func(tm *approval.Terms) { tm.Bounds.Kinds = []string{"Upgrade"} },
		"group of one": func(tm *approval.Terms) {
			tm.Scope.Target = approval.Target{Kind: approval.TargetGroup, Ref: "instance/uid-1"}
		},
		"teardown called routine": func(tm *approval.Terms) {
			tm.Bounds.Kinds = []string{"instance.Teardown"}
			tm.Approvers.Required, tm.Approvers.SelfRule = 2, approval.SelfNever
			tm.Approvers.Authorities = []string{AuthorityApproveDestructive}
		},
		"two lines": func(tm *approval.Terms) { tm.Bounds.MaxLinesPerOperation = 2 },
		"two open":  func(tm *approval.Terms) { tm.Bounds.MaxOperationsOpen = 2 },
	} {
		env := approved(t, step(ActionUpgrade), eff, by("bob@example.com", approval.CoolingOff))
		edit(&env.Terms)
		env = restamp(env)
		if d := Evaluate(env, "instance/uid-1", answers(env, 2, now.Add(time.Minute)), eff, now); d.Outcome != approval.Refuse || d.Code != approval.CodeInvalidEnvelope {
			t.Errorf("%s: got %s/%s (%s)", name, d.Outcome, d.Code, d.Detail)
		}
	}
	// A SINGLE target with members is not a valid envelope at all: core refuses to digest it.
	withMembers := approved(t, step(ActionUpgrade), eff, by("bob@example.com", approval.CoolingOff))
	withMembers.Terms.Scope.Target.Members = []string{"instance/uid-2"}
	if _, err := approval.Digest(withMembers.Terms); err == nil {
		t.Error("single with members: terms were digested")
	}
	// The unedited envelope is admitted, so each refusal above is the edit's.
	env := approved(t, step(ActionUpgrade), eff, by("bob@example.com", approval.CoolingOff))
	expect(t, Evaluate(env, "instance/uid-1", answers(env, 2, now.Add(time.Minute)), eff, now), approval.Admit, "")
}

// Relaxing approvalExpiry after the request never revives an approval: the life recorded in the
// terms still bounds it.
func TestRelaxedExpiryDoesNotReviveAnApproval(t *testing.T) {
	tight := settings.Resolve(nil, map[string]string{"approvalExpiry": "10m"})
	env := approved(t, step(ActionUpgrade), tight, by("bob@example.com", 2*time.Minute))
	loose := settings.Resolve(nil, nil)
	late := t0.Add(15 * time.Minute)
	expect(t, Evaluate(env, "instance/uid-1", answers(env, 2, late.Add(time.Hour)), loose, late), approval.Refuse, approval.CodeNotApproved)
	now := t0.Add(5 * time.Minute)
	d := Evaluate(env, "instance/uid-1", answers(env, 2, now.Add(time.Hour)), loose, now)
	expect(t, d, approval.Admit, "")
	if want := t0.Add(12 * time.Minute); !d.Deadline.Equal(want) {
		t.Fatalf("deadline %s, want the recorded life's end %s", d.Deadline, want)
	}
}

// Terms carry the settings they were built under, and the caller supplies them; the effective
// settings now are applied as well, so terms cannot loosen what a project has tightened since.
func TestTermsCannotLoosenTheEffectiveSettings(t *testing.T) {
	def := settings.Resolve(nil, nil)
	tight := settings.Resolve(nil, map[string]string{"stepUpMaxAge": "1m"})
	// A second factor two minutes old, under terms built with the default five-minute age.
	old := by("bob@example.com", 3*time.Minute)
	stepUp := old.At.Add(-2 * time.Minute)
	old.StepUpAt = &stepUp
	env := approved(t, step(ActionUpgrade), def, old)
	now := t0.Add(4 * time.Minute)
	expect(t, Evaluate(env, "instance/uid-1", answers(env, 2, now.Add(time.Hour)), def, now), approval.Admit, "")
	expect(t, Evaluate(env, "instance/uid-1", answers(env, 2, now.Add(time.Hour)), tight, now), approval.Refuse, approval.CodeNotApproved)
	if got := Counted(env, answers(env, 2, now.Add(time.Hour)), tight, now); len(got) != 0 {
		t.Fatalf("counted %v under the tightened step-up age", got)
	}

	// Terms that stretch the approval wait past the effective one: an approval given after the
	// effective wait does not stand, whatever the terms say.
	terms, err := Terms(step(ActionUpgrade), def)
	if err != nil {
		t.Fatal(err)
	}
	terms.Expiry.ApproveBy = terms.Expiry.RequestedAt.Add(48 * time.Hour)
	terms.Expiry.ExpiresAt = terms.Expiry.ApproveBy.Add(30 * time.Minute)
	digest, err := approval.Digest(terms)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		after time.Duration
		want  approval.Outcome
	}{{2 * time.Minute, approval.Admit}, {30 * time.Hour, approval.Refuse}} {
		a := by("bob@example.com", tc.after)
		a.TermsDigest = digest
		env := approval.Envelope{Terms: terms, State: approval.StateApproved, Approvals: []approval.Approval{a}}
		now := a.At.Add(time.Minute)
		d := Evaluate(env, "instance/uid-1", answers(env, 2, now.Add(time.Hour)), def, now)
		if d.Outcome != tc.want {
			t.Fatalf("approval %s after the request: %s/%s %s", tc.after, d.Outcome, d.Code, d.Detail)
		}
		if counted := Counted(env, answers(env, 2, now.Add(time.Hour)), def, now); (len(counted) == 1) != (tc.want == approval.Admit) {
			t.Fatalf("approval %s after the request: counted %v", tc.after, counted)
		}
	}
}

// Counted is what an admission rests on: an approval Evaluate does not let stand is not counted,
// and terms the rule would not build count nothing.
func TestCountedIsWhatEvaluateCounts(t *testing.T) {
	eff := settings.Resolve(nil, map[string]string{"approvalExpiry": "10m"})
	env := approved(t, step(ActionUpgrade), settings.Resolve(nil, nil), by("bob@example.com", 2*time.Minute),
		by("cy@example.com", 20*time.Minute))
	now := t0.Add(21 * time.Minute)
	ans := answers(env, 3, now.Add(time.Hour))
	expect(t, Evaluate(env, "instance/uid-1", ans, eff, now), approval.Admit, "")
	got := Counted(env, ans, eff, now)
	if len(got) != 1 || got[0].Principal != "cy@example.com" {
		t.Fatalf("counted %v, want only the approval still within the effective life", got)
	}
	// Core's own Counted, given the whole envelope, would count the lapsed approval too.
	if len(approval.Counted(env, ans, now)) != 2 {
		t.Fatal("the control no longer distinguishes the two")
	}
	weak := env
	weak.Terms.Approvers.Required = 2
	if got := Counted(weak, ans, eff, now); got != nil {
		t.Fatalf("counted %v under terms the rule does not build", got)
	}
}
