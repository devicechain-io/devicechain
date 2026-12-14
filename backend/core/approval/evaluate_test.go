// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package approval

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
)

// approvedStep is an approved executor step: bob approved at t0+2m.
func approvedStep() Envelope {
	return Envelope{Terms: stepTerms(), State: StateApproved,
		Approvals: []Approval{approvalBy("bob@example.com", "s-bob", 2*time.Minute)}}
}

func expect(t *testing.T, d Decision, outcome Outcome, code Code) {
	t.Helper()
	if d.Outcome != outcome || d.Code != code {
		t.Fatalf("got %s/%s (%s), want %s/%s", d.Outcome, d.Code, d.Detail, outcome, code)
	}
}

func TestEvaluateAdmitsWithTheEarliestDeadline(t *testing.T) {
	env := approvedStep()
	now := t0.Add(5 * time.Minute)
	obs := now.Add(-10 * time.Second)

	ans := allYes(env, obs, now.Add(5*time.Second))
	d := evaluate(env, stepRequest(), ans, now)
	expect(t, d, Admit, "")
	if !d.Deadline.Equal(now.Add(5 * time.Second)) {
		t.Fatalf("deadline %s: the lease is the earliest bound", d.Deadline)
	}

	ans.LeaseDeadline = now.Add(time.Hour)
	d = evaluate(env, stepRequest(), ans, now)
	if want := obs.Add(60 * time.Second); !d.Deadline.Equal(want) {
		t.Fatalf("deadline %s, want the condition's evidence age %s", d.Deadline, want)
	}

	ans.Conditions = nil
	env.Terms.Conditions = nil
	d = evaluate(env, stepRequest(), ans, now)
	if want := t0.Add(2*time.Minute + ExecutorStepApprovalLife); !d.Deadline.Equal(want) {
		t.Fatalf("deadline %s, want the step approval's life %s", d.Deadline, want)
	}

	ans.LeaseDeadline = t0.Add(48 * time.Hour)
	intent := Envelope{Terms: intentTerms(), State: StateActive,
		Approvals: []Approval{approvalBy("bob@example.com", "s-bob", 2*time.Minute)}}
	intent.Terms.Conditions = nil
	ans = allYes(intent, obs, t0.Add(60*24*time.Hour))
	d = evaluate(intent, intentRequest(), ans, now)
	expect(t, d, Admit, "")
	if !d.Deadline.Equal(intent.Terms.Expiry.ExpiresAt) {
		t.Fatalf("deadline %s, want the envelope's expiry", d.Deadline)
	}
}

func intentRequest() Request {
	return Request{EffectKind: "config.set", OriginClass: control.ClassSchedule, Lines: 50, Devices: 50,
		Targets: devices(50), Values: map[string]string{"brightness": "80.5", "mode": "night"}, OpenOperations: 2,
		Usage: Usage{LinesThisPeriod: 500, OperationsThisPeriod: 10, MaxActuationsOnDevice: 1}}
}

// A missing answer is a hold, never a pass; a definite no refuses.
func TestEvaluateAnswers(t *testing.T) {
	now := t0.Add(5 * time.Minute)
	bob := ApproverKey{"bob@example.com", "s-bob"}
	cases := []struct {
		name    string
		edit    func(*Envelope, *Answers)
		outcome Outcome
		code    Code
	}{
		{"approver unanswered", func(_ *Envelope, a *Answers) { delete(a.Approvers, bob) }, Hold, CodeAuthorityUnavailable},
		{"approver lapsed", func(_ *Envelope, a *Answers) { a.Approvers[bob] = No }, Refuse, CodeAuthorityRevoked},
		{"grantee unanswered", func(_ *Envelope, a *Answers) { a.Grantee = Unknown }, Hold, CodeAuthorityUnavailable},
		{"grantee lapsed", func(_ *Envelope, a *Answers) { a.Grantee = No }, Refuse, CodeAuthorityRevoked},
		{"condition unanswered", func(_ *Envelope, a *Answers) { delete(a.Conditions, "enrollment-verified") }, Hold, CodeConditionStale},
		{"condition unknown", func(_ *Envelope, a *Answers) {
			a.Conditions["enrollment-verified"] = ConditionAnswer{Holds: Unknown, ObservedAt: now}
		}, Hold, CodeConditionStale},
		{"condition too old", func(_ *Envelope, a *Answers) {
			a.Conditions["enrollment-verified"] = ConditionAnswer{Holds: Yes, ObservedAt: now.Add(-60 * time.Second)}
		}, Hold, CodeConditionStale},
		{"condition false", func(_ *Envelope, a *Answers) {
			a.Conditions["enrollment-verified"] = ConditionAnswer{Holds: No, ObservedAt: now}
		}, Refuse, CodeConditionUnmet},
		{"condition false on stale evidence", func(_ *Envelope, a *Answers) {
			a.Conditions["enrollment-verified"] = ConditionAnswer{Holds: No, ObservedAt: now.Add(-60 * time.Second)}
		}, Hold, CodeConditionStale},
		{"condition false on undated evidence", func(_ *Envelope, a *Answers) {
			a.Conditions["enrollment-verified"] = ConditionAnswer{Holds: No}
		}, Hold, CodeConditionStale},
		{"condition false on evidence dated in the future", func(_ *Envelope, a *Answers) {
			a.Conditions["enrollment-verified"] = ConditionAnswer{Holds: No, ObservedAt: now.Add(time.Second)}
		}, Hold, CodeConditionStale},
		{"condition dated in the future", func(_ *Envelope, a *Answers) {
			a.Conditions["enrollment-verified"] = ConditionAnswer{Holds: Yes, ObservedAt: now.Add(time.Second)}
		}, Hold, CodeConditionStale},
		{"condition answered out of range", func(_ *Envelope, a *Answers) {
			a.Conditions["enrollment-verified"] = ConditionAnswer{Holds: Truth(99), ObservedAt: now}
		}, Hold, CodeConditionStale},
		{"grantee answered out of range", func(_ *Envelope, a *Answers) { a.Grantee = Truth(99) }, Hold, CodeAuthorityUnavailable},
		{"approver answered out of range", func(_ *Envelope, a *Answers) { a.Approvers[bob] = Truth(99) }, Hold, CodeAuthorityUnavailable},
		{"agent with the fence answered out of range", func(e *Envelope, a *Answers) {
			agentTerms(&e.Terms)
			a.FenceOpen = Truth(99)
		}, Hold, CodeAuthorityUnavailable},
		{"a definite no is not hidden by a missing answer", func(e *Envelope, a *Answers) {
			agentTerms(&e.Terms)
			a.FenceOpen = Unknown
			a.Grantee = No
		}, Refuse, CodeAuthorityRevoked},
		{"no lease deadline", func(_ *Envelope, a *Answers) { a.LeaseDeadline = time.Time{} }, Hold, CodeAuthorityUnavailable},
		{"lease already past", func(_ *Envelope, a *Answers) { a.LeaseDeadline = now }, Hold, CodeAuthorityUnavailable},
		{"agent with the fence closed", func(e *Envelope, a *Answers) {
			agentTerms(&e.Terms)
			a.FenceOpen = No
		}, Refuse, CodeFenceClosed},
		{"agent with the fence unanswered", func(e *Envelope, a *Answers) {
			agentTerms(&e.Terms)
			a.FenceOpen = Unknown
		}, Hold, CodeAuthorityUnavailable},
		{"person ignores the fence", func(_ *Envelope, a *Answers) { a.FenceOpen = Unknown }, Admit, ""},
		{"consumed", func(e *Envelope, _ *Answers) { e.State = StateConsumed }, Refuse, CodeAlreadyConsumed},
		{"revoked", func(e *Envelope, _ *Answers) { e.State = StateRevoked }, Refuse, CodeEnvelopeRevoked},
		{"expired state", func(e *Envelope, _ *Answers) { e.State = StateExpired }, Refuse, CodeEnvelopeExpired},
		{"requested", func(e *Envelope, _ *Answers) { e.State = StateRequested }, Refuse, CodeNotApproved},
		{"unknown state", func(e *Envelope, _ *Answers) { e.State = "" }, Refuse, CodeInvalidEnvelope},
		{"one-time read as active", func(e *Envelope, _ *Answers) { e.State = StateActive }, Refuse, CodeInvalidEnvelope},
		{"past expiry", func(e *Envelope, _ *Answers) { e.Terms.Expiry.ExpiresAt = now }, Refuse, CodeEnvelopeExpired},
		{"not yet valid", func(e *Envelope, _ *Answers) { e.Terms.Expiry.NotBefore = at(time.Hour) }, Hold, CodeNotYetValid},
		{"invalid terms", func(e *Envelope, _ *Answers) { e.Terms.Impact = ImpactDestructive }, Refuse, CodeBelowFloor},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			env := approvedStep()
			ans := allYes(env, now, now.Add(5*time.Second))
			c.edit(&env, &ans)
			req := stepRequest()
			if env.Terms.Proposer.Class == ProposerAgent {
				req.OriginClass = control.ClassOptimization
			}
			expect(t, evaluate(env, req, ans, now), c.outcome, c.code)
		})
	}
}

func agentTerms(x *Terms) {
	x.Proposer = Proposer{Principal: "agent:ops", Class: ProposerAgent}
	x.OriginClassMax = control.ClassOptimization
}

// An effect outside the terms is refused.
func TestEvaluateBounds(t *testing.T) {
	now := t0.Add(5 * time.Minute)
	cases := map[string]func(*Request){
		"another effect kind":      func(r *Request) { r.EffectKind = "facets.set" },
		"higher origin class":      func(r *Request) { r.OriginClass = control.ClassManual },
		"unrecorded origin class":  func(r *Request) { r.OriginClass = "" },
		"too many lines":           func(r *Request) { r.Lines = 51 },
		"too many devices":         func(r *Request) { r.Devices = 51 },
		"too many open operations": func(r *Request) { r.OpenOperations = 3 },
		"no open operation":        func(r *Request) { r.OpenOperations = 0 },
		"a point outside":          func(r *Request) { r.Values["other"] = "1" },
		"above the range":          func(r *Request) { r.Values["brightness"] = "80.51" },
		"below the range":          func(r *Request) { r.Values["brightness"] = "-0.1" },
		"not a decimal":            func(r *Request) { r.Values["brightness"] = "8e1" },
		"outside the enum":         func(r *Request) { r.Values["mode"] = "day" },
		"rate lines":               func(r *Request) { r.Usage.LinesThisPeriod = 501 },
		"rate operations":          func(r *Request) { r.Usage.OperationsThisPeriod = 11 },
		"negative usage":           func(r *Request) { r.Usage.LinesThisPeriod = -1 },
	}
	env := Envelope{Terms: intentTerms(), State: StateActive,
		Approvals: []Approval{approvalBy("bob@example.com", "s-bob", 2*time.Minute)}}
	ans := allYes(env, now, now.Add(5*time.Second))
	expect(t, evaluate(env, intentRequest(), ans, now), Admit, "")
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			req := intentRequest()
			edit(&req)
			expect(t, evaluate(env, req, ans, now), Refuse, CodeOutsideEnvelope)
		})
	}
	// The edges are inside.
	req := intentRequest()
	req.Values["brightness"] = "0"
	expect(t, evaluate(env, req, ans, now), Admit, "")
}

// Only people, bound to a sign-in, with a fresh second factor, inside the window, count; a
// principal counts once.
func TestEvaluateCountsApprovals(t *testing.T) {
	now := t0.Add(10 * time.Minute)
	cases := []struct {
		name  string
		edit  func(*Approval)
		count bool
	}{
		{"valid", func(*Approval) {}, true},
		{"no sid", func(a *Approval) { a.Sid = "" }, false},
		{"an agent", func(a *Approval) { a.Class = ProposerAgent }, false},
		{"no second factor", func(a *Approval) { a.StepUpAt = nil }, false},
		{"second factor too old", func(a *Approval) { a.StepUpAt = at(2*time.Minute - 301*time.Second) }, false},
		{"second factor at the edge", func(a *Approval) { a.StepUpAt = at(2*time.Minute - 300*time.Second) }, true},
		{"second factor after the approval", func(a *Approval) { a.StepUpAt = at(3 * time.Minute) }, false},
		{"before the request", func(a *Approval) { a.At, a.StepUpAt = t0.Add(-time.Second), at(-time.Minute) }, false},
		{"in the future", func(a *Approval) { a.At, a.StepUpAt = now.Add(time.Second), at(9*time.Minute) }, false},
		{"after approve-by", func(a *Approval) {
			a.At, a.StepUpAt = t0.Add(25*time.Hour), at(25*time.Hour-time.Minute)
		}, false},
		{"marked self-approved by someone else", func(a *Approval) { a.SelfApproved = true }, false},
		{"the proposer, self rule NEVER", func(a *Approval) { a.Principal = "ada@example.com" }, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			env := approvedStep()
			env.Terms.Conditions = nil
			c.edit(&env.Approvals[0])
			ans := allYes(env, now, now.Add(time.Second))
			want, code := Admit, Code("")
			if !c.count {
				want, code = Refuse, CodeNotApproved
			}
			expect(t, evaluate(env, stepRequest(), ans, now), want, code)
		})
	}

	// A principal approving twice counts once, through the sign-in answered for.
	env := Envelope{Terms: stepTerms(), State: StateApproved}
	env.Terms.Impact, env.Terms.Approvers.Required = ImpactDestructive, 2
	env.Terms.Conditions = nil
	env.Approvals = []Approval{approvalBy("bob@example.com", "s1", time.Minute), approvalBy("bob@example.com", "s2", 2*time.Minute)}
	ans := allYes(env, now, now.Add(time.Second))
	expect(t, evaluate(env, stepRequest(), ans, now), Refuse, CodeNotApproved)
	env.Approvals = append(env.Approvals, approvalBy("cy@example.com", "s3", 3*time.Minute))
	ans = allYes(env, now, now.Add(time.Second))
	expect(t, evaluate(env, stepRequest(), ans, now), Admit, "")

	// Two approvals required: the proposer is excluded even when they approved.
	env.Approvals = []Approval{approvalBy("ada@example.com", "s0", time.Minute), approvalBy("cy@example.com", "s3", 3*time.Minute)}
	ans = allYes(env, now, now.Add(time.Second))
	expect(t, evaluate(env, stepRequest(), ans, now), Refuse, CodeNotApproved)
}

// An approval given after approve-by never counts, even while the envelope has not expired.
func TestEvaluateRefusesALateApproval(t *testing.T) {
	env := Envelope{Terms: intentTerms(), State: StateActive}
	env.Terms.Conditions = nil
	late := approvalBy("bob@example.com", "s-bob", 25*time.Hour)
	env.Approvals = []Approval{late}
	now := t0.Add(26 * time.Hour)
	expect(t, evaluate(env, intentRequest(), allYes(env, now, now.Add(time.Second)), now), Refuse, CodeNotApproved)
	env.Approvals[0] = approvalBy("bob@example.com", "s-bob", 23*time.Hour)
	expect(t, evaluate(env, intentRequest(), allYes(env, now, now.Add(time.Second)), now), Admit, "")
}

// An executor-step approval stands for ExecutorStepApprovalLife after it is given.
func TestEvaluateExecutorStepApprovalLife(t *testing.T) {
	env := approvedStep()
	env.Terms.Conditions = nil
	given := env.Approvals[0].At
	before := given.Add(ExecutorStepApprovalLife - time.Second)
	expect(t, evaluate(env, stepRequest(), allYes(env, before, before.Add(time.Hour)), before), Admit, "")
	after := given.Add(ExecutorStepApprovalLife)
	expect(t, evaluate(env, stepRequest(), allYes(env, after, after.Add(time.Hour)), after), Refuse, CodeNotApproved)

	// A standing intent's approval has no such life.
	intent := Envelope{Terms: intentTerms(), State: StateActive, Approvals: env.Approvals}
	intent.Terms.Conditions = nil
	late := given.Add(7 * 24 * time.Hour)
	expect(t, evaluate(intent, intentRequest(), allYes(intent, late, late.Add(time.Hour)), late), Admit, "")
}

// The sole-administrator path: every condition is needed, and it counts as one approval.
func TestEvaluateSoleAdminCoolingOff(t *testing.T) {
	selfEnv := func() Envelope {
		terms := stepTerms()
		terms.Conditions = nil
		terms.Approvers.SelfRule = SelfSoleAdminCoolingOff
		a := approvalBy("ada@example.com", "s-ada", CoolingOff)
		a.SelfApproved, a.Confirmation = true, "1 instance.upgrade"
		return Envelope{Terms: terms, State: StateApproved, Approvals: []Approval{a}}
	}
	now := t0.Add(CoolingOff + time.Minute)
	answers := func(env Envelope, eligible *int) Answers {
		a := allYes(env, now, now.Add(time.Second))
		a.EligibleApprovers = eligible
		return a
	}

	env := selfEnv()
	if got := ExpectedConfirmation(env.Terms); got != "1 instance.upgrade" {
		t.Fatalf("confirmation %q", got)
	}
	expect(t, evaluate(env, stepRequest(), answers(env, intp(1)), now), Admit, "")

	t.Run("a false condition wins over a missing eligible count", func(t *testing.T) {
		env := selfEnv()
		env.Terms.Conditions = stepTerms().Conditions
		ans := answers(env, intp(1))
		expect(t, evaluate(env, stepRequest(), ans, now), Admit, "")

		ans.EligibleApprovers = nil
		expect(t, evaluate(env, stepRequest(), ans, now), Hold, CodeAuthorityUnavailable)
		ans.Conditions["enrollment-verified"] = ConditionAnswer{Holds: No, ObservedAt: now}
		expect(t, evaluate(env, stepRequest(), ans, now), Refuse, CodeConditionUnmet)

		// A No that cannot be relied on is no definite answer: the missing count still holds.
		for name, observed := range map[string]time.Time{
			"at the age limit": now.Add(-time.Duration(env.Terms.Conditions[0].MaxAgeSeconds) * time.Second),
			"stale":            now.Add(-time.Hour),
			"undated":          {},
			"future-dated":     now.Add(time.Second),
		} {
			t.Run(name, func(t *testing.T) {
				ans.Conditions["enrollment-verified"] = ConditionAnswer{Holds: No, ObservedAt: observed}
				expect(t, evaluate(env, stepRequest(), ans, now), Hold, CodeAuthorityUnavailable)
				withCount := ans
				withCount.EligibleApprovers = intp(1)
				expect(t, evaluate(env, stepRequest(), withCount, now), Hold, CodeConditionStale)
			})
		}
	})

	cases := []struct {
		name     string
		edit     func(*Envelope)
		eligible *int
		outcome  Outcome
		code     Code
	}{
		{"a second eligible approver exists", func(*Envelope) {}, intp(2), Refuse, CodeNotApproved},
		{"no eligible approver counted", func(*Envelope) {}, intp(0), Refuse, CodeNotApproved},
		{"the eligible count did not answer", func(*Envelope) {}, nil, Hold, CodeAuthorityUnavailable},
		{"before the cooling-off ends", func(e *Envelope) {
			e.Approvals[0].At, e.Approvals[0].StepUpAt = t0.Add(CoolingOff-time.Second), at(CoolingOff-time.Minute)
		}, intp(1), Refuse, CodeNotApproved},
		{"wrong confirmation", func(e *Envelope) { e.Approvals[0].Confirmation = "yes" }, intp(1), Refuse, CodeNotApproved},
		{"not marked self-approved", func(e *Envelope) { e.Approvals[0].SelfApproved = false }, intp(1), Refuse, CodeNotApproved},
		{"self rule NEVER", func(e *Envelope) { e.Terms.Approvers.SelfRule = SelfNever }, intp(1), Refuse, CodeNotApproved},
		{"the approver's sign-in lapsed", func(e *Envelope) {}, intp(1), Refuse, CodeAuthorityRevoked},
		{"the approver's sign-in lapsed and the eligible count did not answer", func(e *Envelope) {}, nil, Refuse, CodeAuthorityRevoked},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			env := selfEnv()
			c.edit(&env)
			ans := answers(env, c.eligible)
			if c.code == CodeAuthorityRevoked {
				ans.Approvers[ApproverKey{"ada@example.com", "s-ada"}] = No
			}
			expect(t, evaluate(env, stepRequest(), ans, now), c.outcome, c.code)
		})
	}

	// Validate refuses the rule where it can never apply, so Evaluate refuses those terms too.
	env = selfEnv()
	env.Terms.Impact = ImpactDestructive
	expect(t, evaluate(env, stepRequest(), answers(env, intp(1)), now), Refuse, CodeBelowFloor)
}

// Counted lists exactly the approvals an admission rests on, in their order.
func TestCountedListsTheApprovalsThatStand(t *testing.T) {
	now := t0.Add(CoolingOff + 10*time.Minute)
	env := Envelope{Terms: stepTerms(), State: StateApproved}
	env.Terms.Conditions = nil
	digest, err := Digest(env.Terms)
	if err != nil {
		t.Fatal(err)
	}
	valid := func(principal, sid string, d time.Duration) Approval {
		a := approvalBy(principal, sid, d)
		a.TermsDigest = digest
		return a
	}
	bob, cy, dee := valid("bob@example.com", "s1", CoolingOff+time.Minute), valid("cy@example.com", "s2", CoolingOff+2*time.Minute),
		valid("dee@example.com", "s3", CoolingOff+3*time.Minute)
	other := valid("eve@example.com", "s4", CoolingOff+time.Minute)
	other.TermsDigest = "sha256:other"
	stale := valid("fay@example.com", "s5", CoolingOff+time.Minute)
	stale.StepUpAt = at(-time.Hour)
	selfish := valid("gus@example.com", "s6", CoolingOff+time.Minute)
	selfish.SelfApproved = true
	proposer := valid("ada@example.com", "s7", CoolingOff+time.Minute)
	env.Approvals = []Approval{dee, other, bob, stale, selfish, proposer, cy}
	ans := allYes(env, now, now.Add(time.Second))
	ans.Approvers[ApproverKey{"cy@example.com", "s2"}] = No
	ans.Approvers[ApproverKey{"dee@example.com", "s3"}] = Unknown

	got := Counted(env, ans, now)
	if len(got) != 1 || got[0] != bob {
		t.Fatalf("counted %+v, want bob's approval alone", got)
	}

	// The proposer counts through the self-approval rule, and only through it.
	env.Terms.Approvers.SelfRule = SelfSoleAdminCoolingOff
	digest, _ = Digest(env.Terms)
	proposer.TermsDigest, bob.TermsDigest = digest, digest
	proposer.SelfApproved, proposer.Confirmation = true, ExpectedConfirmation(env.Terms)
	env.Approvals = []Approval{proposer, bob}
	ans = allYes(env, now, now.Add(time.Second))
	ans.EligibleApprovers = intp(1)
	if got := Counted(env, ans, now); len(got) != 2 || got[0] != proposer || got[1] != bob {
		t.Fatalf("counted %+v, want the proposer then bob", got)
	}
	ans.EligibleApprovers = nil
	if got := Counted(env, ans, now); len(got) != 1 || got[0] != bob {
		t.Fatalf("counted %+v, want bob alone while the eligible count is unanswered", got)
	}

	// Terms that do not digest count nothing.
	env.Terms.Bounds.Values = map[string]ValueBound{"release": {Min: str("x")}}
	if _, err := Digest(env.Terms); err == nil {
		t.Fatal("the broken terms digest after all")
	}
	if got := Counted(env, ans, now); got != nil {
		t.Fatalf("counted %+v from terms that do not digest", got)
	}
}
