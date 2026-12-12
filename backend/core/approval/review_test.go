// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package approval

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/ledger"
)

// An approval counts only for the exact terms it approved.
func TestApprovalDoesNotCarryToChangedTerms(t *testing.T) {
	now := t0.Add(5 * time.Minute)
	env := approvedStep()
	env.Terms.Conditions = nil
	old := mustDigest(t, env.Terms)
	env.Approvals[0].TermsDigest = old
	ans := allYes(env, now, now.Add(time.Second))
	expect(t, Evaluate(env, stepRequest(), ans, now), Admit, "")

	for name, edit := range map[string]func(*Terms){
		"subject digest": func(x *Terms) { x.Subject.Digest = "sha256:ff" },
		"another kind":   func(x *Terms) { x.Bounds.Kinds = []string{"instance.upgrade", "instance.teardown"} },
		"later expiry":   func(x *Terms) { x.Expiry.ExpiresAt = x.Expiry.ExpiresAt.Add(time.Hour) },
	} {
		changed := env
		edit(&changed.Terms)
		if d := Evaluate(changed, stepRequest(), ans, now); d.Outcome != Refuse || d.Code != CodeNotApproved {
			t.Errorf("%s: %s/%s", name, d.Outcome, d.Code)
		}
	}
	env.Approvals[0].TermsDigest = ""
	expect(t, Evaluate(env, stepRequest(), ans, now), Refuse, CodeNotApproved)
}

func TestEvaluateTargets(t *testing.T) {
	now := t0.Add(5 * time.Minute)
	step := approvedStep()
	step.Terms.Conditions = nil
	stepAns := allYes(step, now, now.Add(time.Second))
	for name, targets := range map[string][]string{
		"another instance": {"instance/prod-2"},
		"two instances":    {"instance/prod-1", "instance/prod-2"},
		"no target":        nil,
	} {
		req := stepRequest()
		req.Targets = targets
		if d := evaluate(step, req, stepAns, now); d.Outcome != Refuse || d.Code != CodeOutsideEnvelope {
			t.Fatalf("%s: %s/%s", name, d.Outcome, d.Code)
		}
	}

	listed := Envelope{Terms: intentTerms(), State: StateActive, Approvals: []Approval{approvalBy("bob@example.com", "s-bob", time.Minute)}}
	listed.Terms.Conditions = nil
	listed.Terms.Scope.Target = Target{Kind: TargetList, MemberDigest: "sha256:ee", Members: devices(50)}
	ans := allYes(listed, now, now.Add(time.Second))
	ans.TargetsInScope = Unknown // not read for an explicit member set
	expect(t, evaluate(listed, intentRequest(), ans, now), Admit, "")
	req := intentRequest()
	req.Targets[0] = "outsider"
	expect(t, evaluate(listed, req, ans, now), Refuse, CodeOutsideEnvelope)
	req = intentRequest()
	req.Targets[1] = req.Targets[0]
	expect(t, evaluate(listed, req, ans, now), Refuse, CodeOutsideEnvelope)

	group := Envelope{Terms: intentTerms(), State: StateActive, Approvals: listed.Approvals}
	group.Terms.Conditions = nil
	ans = allYes(group, now, now.Add(time.Second))
	expect(t, evaluate(group, intentRequest(), ans, now), Admit, "")
	ans.TargetsInScope = No
	expect(t, evaluate(group, intentRequest(), ans, now), Refuse, CodeOutsideEnvelope)
	ans.TargetsInScope = Unknown
	expect(t, evaluate(group, intentRequest(), ans, now), Hold, CodeAuthorityUnavailable)
	ans.TargetsInScope = Truth(7)
	expect(t, evaluate(group, intentRequest(), ans, now), Hold, CodeAuthorityUnavailable)
	ans.TargetsInScope = Yes
	req = intentRequest()
	req.Targets = devices(51)
	expect(t, evaluate(group, req, ans, now), Refuse, CodeOutsideEnvelope)
}

// A standing scope over the rollout floor needs two approvers whatever its per-request ceiling.
func TestStandingFloorCountsTheWholeScope(t *testing.T) {
	x := intentTerms()
	x.Scope.Count = RolloutTwoPersonOver + 1
	if CodeOf(Validate(x)) != CodeBelowFloor {
		t.Fatal("a 101-target standing scope with one approver validated")
	}
}

func TestPrincipalSpelling(t *testing.T) {
	for _, p := range []string{"Ada@example.com", " ada@example.com", "ada@EXAMPLE.com", "ada@exämple.com", ""} {
		x := stepTerms()
		x.Proposer.Principal = p
		if CodeOf(Validate(x)) != CodeInvalidEnvelope {
			t.Errorf("proposer %q validated", p)
		}
	}
	x := stepTerms()
	x.Proposer.Principal = "ädä@xn--exmple-cua.com"
	if err := Validate(x); err != nil {
		t.Fatalf("a canonical unicode local part with an IDNA domain: %v", err)
	}
	// The proposer, spelled differently, never counts as an independent approver.
	now := t0.Add(5 * time.Minute)
	env := approvedStep()
	env.Terms.Conditions = nil
	env.Approvals = []Approval{approvalBy("Ada@example.com", "s-ada", 2*time.Minute)}
	expect(t, evaluate(env, stepRequest(), allYes(env, now, now.Add(time.Second)), now), Refuse, CodeNotApproved)
}

func TestUsageMustIncludeTheRequest(t *testing.T) {
	now := t0.Add(5 * time.Minute)
	env := Envelope{Terms: intentTerms(), State: StateActive, Approvals: []Approval{approvalBy("bob@example.com", "s-bob", time.Minute)}}
	env.Terms.Conditions = nil
	ans := allYes(env, now, now.Add(time.Second))
	for name, edit := range map[string]func(*Usage){
		"no operation counted": func(u *Usage) { u.OperationsThisPeriod = 0 },
		"lines below request":  func(u *Usage) { u.LinesThisPeriod = 49 },
		"no actuation counted": func(u *Usage) { u.MaxActuationsOnDevice = 0 },
		"negative lines":       func(u *Usage) { u.LinesThisPeriod = -1 },
	} {
		req := intentRequest()
		edit(&req.Usage)
		if d := evaluate(env, req, ans, now); d.Outcome != Refuse || d.Code != CodeOutsideEnvelope {
			t.Errorf("%s: %s/%s", name, d.Outcome, d.Code)
		}
	}
	env.Terms.Rate.MaxOperationsPerPeriod = i64(0)
	expect(t, evaluate(env, intentRequest(), ans, now), Refuse, CodeOutsideEnvelope)
}

func TestInvalidUTF8IsRefused(t *testing.T) {
	for name, edit := range map[string]func(*Terms){
		"point":     func(x *Terms) { x.Scope.Points = []string{"release", "\xff"} },
		"enum":      func(x *Terms) { x.Bounds.Values["release"] = ValueBound{Enum: []string{"\xff"}} },
		"value key": func(x *Terms) { x.Bounds.Values = map[string]ValueBound{"\xff": {Enum: []string{"a"}}} },
		"subject":   func(x *Terms) { x.Subject.Ref = "op\xff" },
		"condition": func(x *Terms) { x.Conditions[0].Name = "c\xff" },
	} {
		x := stepTerms()
		edit(&x)
		if CodeOf(Validate(x)) != CodeInvalidEnvelope {
			t.Errorf("%s: validated", name)
		}
	}
	a, b := stepTerms(), stepTerms()
	a.Subject.Ref, b.Subject.Ref = "op\uFFFD", "op\xff"
	if _, err := Digest(b); err == nil {
		t.Fatal("an invalid string digested")
	}
	mustDigest(t, a)
}

func TestCompareApprovalWindow(t *testing.T) {
	for name, c := range map[string]struct {
		edit func(*Terms)
		want Change
	}{
		"approve-by later":   {func(x *Terms) { x.Expiry.ApproveBy = x.Expiry.ApproveBy.Add(time.Hour) }, ledger.PolicyWider},
		"approve-by earlier": {func(x *Terms) { x.Expiry.ApproveBy = x.Expiry.ApproveBy.Add(-time.Hour) }, ledger.PolicyIncomparable},
		"requested earlier":  {func(x *Terms) { x.Expiry.RequestedAt = x.Expiry.RequestedAt.Add(-time.Hour) }, ledger.PolicyWider},
		"requested later":    {func(x *Terms) { x.Expiry.RequestedAt = x.Expiry.RequestedAt.Add(time.Minute) }, ledger.PolicyIncomparable},
	} {
		req := intentTerms()
		c.edit(&req)
		if got := Compare(intentTerms(), req); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		} else if Reusable(got) {
			t.Errorf("%s: changed approval window is reusable", name)
		}
	}
}

func TestDurationsCannotOverflow(t *testing.T) {
	for name, edit := range map[string]func(*Terms){
		"wrapping step-up age": func(x *Terms) { x.Approvers.StepUpMaxAgeSeconds = 18446744074 },
		"huge evidence age":    func(x *Terms) { x.Conditions[0].MaxAgeSeconds = 18446744074 },
		"evidence over a day":  func(x *Terms) { x.Conditions[0].MaxAgeSeconds = int64(MaxEvidenceAge/time.Second) + 1 },
		"huge rate period":     func(x *Terms) { x.Rate.PeriodSeconds = 18446744074 },
	} {
		x := intentTerms()
		edit(&x)
		if Validate(x) == nil {
			t.Errorf("%s: validated", name)
		}
	}
	x := intentTerms()
	x.Conditions[0].MaxAgeSeconds = int64(MaxEvidenceAge / time.Second)
	if err := Validate(x); err != nil {
		t.Fatal(err)
	}
}

// The order approvals were recorded in never changes the verdict.
func TestApprovalOrderDoesNotMatter(t *testing.T) {
	now := t0.Add(5 * time.Minute)
	first, second := approvalBy("bob@example.com", "s1", time.Minute), approvalBy("bob@example.com", "s2", 2*time.Minute)
	for _, approvals := range [][]Approval{{first, second}, {second, first}} {
		env := approvedStep()
		env.Terms.Conditions = nil
		env.Approvals = approvals
		ans := allYes(env, now, now.Add(time.Second))
		ans.Approvers[ApproverKey{"bob@example.com", "s1"}] = No
		expect(t, evaluate(env, stepRequest(), ans, now), Admit, "")
		ans.Approvers[ApproverKey{"bob@example.com", "s2"}] = Unknown
		expect(t, evaluate(env, stepRequest(), ans, now), Hold, CodeAuthorityUnavailable)
		ans.Approvers[ApproverKey{"bob@example.com", "s2"}] = No
		expect(t, evaluate(env, stepRequest(), ans, now), Refuse, CodeAuthorityRevoked)
	}
}

func TestEmptyEnumIsAbsent(t *testing.T) {
	a, b := intentTerms(), intentTerms()
	b.Bounds.Values["brightness"] = ValueBound{Min: str("0"), Max: str("80.5"), Enum: []string{}}
	if mustDigest(t, a) != mustDigest(t, b) {
		t.Fatal("an empty enum changed the digest")
	}
	if got := Compare(a, b); got != ledger.PolicySame {
		t.Fatalf("Compare %s", got)
	}
}

// The per-request device ceiling alone also triggers the standing floor.
func TestStandingFloorCountsTheDeviceCeiling(t *testing.T) {
	x := intentTerms()
	x.Scope.MaxDevices = RolloutTwoPersonOver + 1
	if CodeOf(Validate(x)) != CodeBelowFloor {
		t.Fatal("a standing ceiling of 101 devices with one approver validated")
	}
}

// An executor-step approval past its life does not cap the deadline set by a live one.
func TestExpiredStepApprovalDoesNotBlockALiveOne(t *testing.T) {
	env := approvedStep()
	env.Terms.Conditions = nil
	env.Approvals = []Approval{approvalBy("bob@example.com", "s1", time.Minute), approvalBy("cy@example.com", "s2", 40*time.Minute)}
	now := t0.Add(45 * time.Minute)
	d := evaluate(env, stepRequest(), allYes(env, now, now.Add(time.Hour)), now)
	expect(t, d, Admit, "")
	if want := t0.Add(40*time.Minute + ExecutorStepApprovalLife); !d.Deadline.Equal(want) {
		t.Fatalf("deadline %s, want %s", d.Deadline, want)
	}
}
