// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package control

import "testing"

func TestBuildGateDoesNotApplyAnEnforceFixture(t *testing.T) {
	now, effect, hold := admissionFixture()
	raw := DecisionFromVerdict(Admit(effect, []Claim{hold}, now))
	if raw.Result != OutcomeWouldRefuse || raw.Reason != ReasonControlHold {
		t.Fatalf("fixture needs a real hold refusal, got %+v", raw)
	}
	active := enforcingFixture()
	for _, decision := range []Decision{raw, UnknownDecision(ReasonTimeout), {Result: OutcomeWouldDefer}, {Result: OutcomeNoEvidence}} {
		if got := ResolveAction(active, active.PolicyStamp, decision); got != (Resolution{ModeShadow, ActionContinue}) {
			t.Errorf("build applied %s under an enforce fixture: %+v", decision.Result, got)
		}
	}
}

func TestV112PolicyAlwaysResolvesShadow(t *testing.T) {
	for _, tc := range []struct {
		requested Mode
		effective Mode
		valid     bool
	}{
		{"", "", true},
		{ModeInherit, ModeShadow, true},
		{ModeShadow, ModeShadow, true},
		{Mode("ENFORCE"), Mode("ENFORCE"), false},
		{ModeInherit, Mode("ENFORCE"), false},
		{Mode("unknown"), ModeShadow, false},
	} {
		mode, err := ResolveV112Mode(tc.requested, tc.effective)
		if mode != ModeShadow || (err == nil) != tc.valid {
			t.Errorf("requested=%q effective=%q resolved to %q (%v)", tc.requested, tc.effective, mode, err)
		}
	}
}
