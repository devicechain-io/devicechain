// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package approval

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
)

func TestFixturesAreValid(t *testing.T) {
	for name, terms := range map[string]Terms{"step": stepTerms(), "intent": intentTerms()} {
		if err := Validate(terms); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

// Every case here is a policy, or a malformed record, trying to go below a floor or outside the
// closed vocabulary. Each must be refused with its own code.
func TestValidateRefusesBelowFloorsAndUnknowns(t *testing.T) {
	cases := []struct {
		name string
		base func() Terms
		edit func(*Terms)
		code Code
	}{
		{"destructive with one approver", stepTerms, func(x *Terms) { x.Impact = ImpactDestructive }, CodeBelowFloor},
		{"standing over the rollout floor with one approver", intentTerms, func(x *Terms) {
			x.Scope.MaxDevices, x.Scope.Count = RolloutTwoPersonOver+1, RolloutTwoPersonOver+1
		}, CodeBelowFloor},
		{"step-up age above the platform ceiling", intentTerms, func(x *Terms) { x.Approvers.StepUpMaxAgeSeconds = 3601 }, CodeBelowFloor},
		{"executor step-up age above five minutes", stepTerms, func(x *Terms) { x.Approvers.StepUpMaxAgeSeconds = 301 }, CodeBelowFloor},
		{"standing lifetime above 90 days", intentTerms, func(x *Terms) { x.Expiry.ExpiresAt = t0.Add(MaxStandingLifetime + time.Second) }, CodeBelowFloor},
		{"self-approval of a destructive change", stepTerms, func(x *Terms) {
			x.Approvers.SelfRule, x.Impact, x.Approvers.Required = SelfSoleAdminCoolingOff, ImpactDestructive, 2
		}, CodeBelowFloor},
		{"self-approval standing in for a second approver", stepTerms, func(x *Terms) {
			x.Approvers.SelfRule, x.Approvers.Required = SelfSoleAdminCoolingOff, 2
		}, CodeBelowFloor},
		{"self-approval by a non-person", stepTerms, func(x *Terms) {
			x.Approvers.SelfRule, x.Proposer.Class, x.OriginClassMax = SelfSoleAdminCoolingOff, ProposerAgent, control.ClassOptimization
		}, CodeBelowFloor},
		{"self-approval of a SAFETY change", stepTerms, func(x *Terms) {
			x.Approvers.SelfRule, x.OriginClassMax = SelfSoleAdminCoolingOff, control.ClassSafety
		}, CodeBelowFloor},
		{"a delegate granted SAFETY", stepTerms, func(x *Terms) {
			x.Proposer.Class, x.OriginClassMax = ProposerDelegate, control.ClassSafety
		}, CodeBelowFloor},
		{"an agent granted SCHEDULE", stepTerms, func(x *Terms) {
			x.Proposer.Class, x.OriginClassMax = ProposerAgent, control.ClassSchedule
		}, CodeBelowFloor},
		{"an EMERGENCY class", stepTerms, func(x *Terms) { x.OriginClassMax = control.ClassEmergency }, CodeEmergencyNotApprovable},
		{"an agent granted MANUAL", stepTerms, func(x *Terms) { x.Proposer.Class = ProposerAgent }, CodeBelowFloor},
		{"a package granted MANUAL", stepTerms, func(x *Terms) { x.Proposer.Class = ProposerPackage }, CodeBelowFloor},
		{"three approvers", stepTerms, func(x *Terms) { x.Approvers.Required = 3 }, CodeInvalidEnvelope},
		{"no approvers", stepTerms, func(x *Terms) { x.Approvers.Required = 0 }, CodeInvalidEnvelope},
		{"unknown kind", stepTerms, func(x *Terms) { x.Kind = "AUTO" }, CodeInvalidEnvelope},
		{"unknown impact", stepTerms, func(x *Terms) { x.Impact = "" }, CodeInvalidEnvelope},
		{"unknown self rule", stepTerms, func(x *Terms) { x.Approvers.SelfRule = "" }, CodeInvalidEnvelope},
		{"unknown origin class", stepTerms, func(x *Terms) { x.OriginClassMax = "" }, CodeInvalidEnvelope},
		{"standing without a rate", intentTerms, func(x *Terms) { x.Rate = nil }, CodeInvalidEnvelope},
		{"one-time with a rate", stepTerms, func(x *Terms) { x.Rate = &Rate{PeriodSeconds: 60} }, CodeInvalidEnvelope},
		{"duplicate point", stepTerms, func(x *Terms) { x.Scope.Points = []string{"release", "release"} }, CodeInvalidEnvelope},
		{"bound on a point outside the scope", stepTerms, func(x *Terms) {
			x.Bounds.Values = map[string]ValueBound{"other": {Enum: []string{"a"}}}
		}, CodeInvalidEnvelope},
		{"bound with both forms", intentTerms, func(x *Terms) {
			x.Bounds.Values["mode"] = ValueBound{Min: str("1"), Enum: []string{"a"}}
		}, CodeInvalidEnvelope},
		{"empty range", intentTerms, func(x *Terms) { x.Bounds.Values["brightness"] = ValueBound{Min: str("9"), Max: str("8")} }, CodeInvalidEnvelope},
		{"exponent decimal", intentTerms, func(x *Terms) { x.Bounds.Values["brightness"] = ValueBound{Max: str("1e3")} }, CodeInvalidEnvelope},
		{"fraction decimal", intentTerms, func(x *Terms) { x.Bounds.Values["brightness"] = ValueBound{Max: str("1/3")} }, CodeInvalidEnvelope},
		{"expiry before request", stepTerms, func(x *Terms) { x.Expiry.ExpiresAt = t0 }, CodeInvalidEnvelope},
		{"single target with members", stepTerms, func(x *Terms) {
			x.Scope.Target.Members = []string{x.Scope.Target.Ref}
		}, CodeInvalidEnvelope},
		{"member count disagrees", intentTerms, func(x *Terms) { x.Scope.Target.Members = []string{"d1"} }, CodeInvalidEnvelope},
		{"duplicate condition", stepTerms, func(x *Terms) { x.Conditions = append(x.Conditions, x.Conditions[0]) }, CodeInvalidEnvelope},
		{"condition without an evidence age", stepTerms, func(x *Terms) { x.Conditions[0].MaxAgeSeconds = 0 }, CodeInvalidEnvelope},
		{"no subject digest", stepTerms, func(x *Terms) { x.Subject.Digest = "" }, CodeInvalidEnvelope},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			terms := c.base()
			c.edit(&terms)
			err := Validate(terms)
			if got := CodeOf(err); got != c.code {
				t.Fatalf("code %q (%v), want %q", got, err, c.code)
			}
			if _, derr := Digest(terms); derr == nil {
				t.Fatal("invalid terms must have no digest")
			}
		})
	}
}

// The floors bite exactly at their edge: one step inside each is admitted.
func TestValidateAdmitsAtTheFloor(t *testing.T) {
	x := intentTerms()
	x.Scope.MaxDevices, x.Scope.Count = RolloutTwoPersonOver, RolloutTwoPersonOver
	x.Approvers.StepUpMaxAgeSeconds = int64(MaxStepUpAge / time.Second)
	x.Expiry.ExpiresAt = t0.Add(MaxStandingLifetime)
	if err := Validate(x); err != nil {
		t.Fatal(err)
	}
	x.Scope.MaxDevices, x.Scope.Count = RolloutTwoPersonOver+1, RolloutTwoPersonOver+1
	x.Approvers.Required = 2
	if err := Validate(x); err != nil {
		t.Fatalf("two approvers satisfy the rollout floor: %v", err)
	}
	s := stepTerms()
	s.Approvers.SelfRule = SelfSoleAdminCoolingOff
	if err := Validate(s); err != nil {
		t.Fatalf("a routine MANUAL step may carry the self rule: %v", err)
	}
	s = stepTerms()
	s.OriginClassMax = control.ClassSafety
	if err := Validate(s); err != nil {
		t.Fatalf("a person may be granted SAFETY with an independent approver: %v", err)
	}
	s = stepTerms()
	s.Impact, s.Approvers.Required = ImpactDestructive, 2
	if err := Validate(s); err != nil {
		t.Fatal(err)
	}
	if RequiredFloor(s) != 2 || RequiredFloor(stepTerms()) != 1 {
		t.Fatal("RequiredFloor")
	}
}

func TestPinnedFloors(t *testing.T) {
	if RolloutTwoPersonOver != 100 || MaxStepUpAge != time.Hour || ExecutorStepStepUpMaxAge != 5*time.Minute ||
		ExecutorStepApprovalLife != 30*time.Minute || MaxStandingLifetime != 90*24*time.Hour ||
		CoolingOff != time.Hour || MaxRequired != 2 {
		t.Fatal("a platform floor moved: change it deliberately, here and in the record that rules it")
	}
}
