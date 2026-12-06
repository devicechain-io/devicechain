// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package control

import "testing"

func TestV112AdapterDoesNotApplyAnEnforceFixture(t *testing.T) {
	now, effect, hold := admissionFixture()
	raw := DecisionFromVerdict(Admit(effect, []Claim{hold}, now))
	if raw.Result != OutcomeWouldRefuse || raw.Reason != ReasonControlHold {
		t.Fatalf("fixture needs a real hold refusal, got %+v", raw)
	}
	apply := func(action Action) string {
		if action != ActionContinue {
			return "held"
		}
		return "dispatched"
	}
	if got, baseline := apply(V112Action(Mode("ENFORCE"), raw)), apply(ActionContinue); got != baseline {
		t.Fatalf("effect changed from %s to %s", baseline, got)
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
