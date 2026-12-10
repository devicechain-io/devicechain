// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package stepapproval

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/approval"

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
