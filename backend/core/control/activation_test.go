// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package control

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func enforcingFixture() Activation {
	return Activation{PolicyStamp: PolicyStamp{Tenant: "a", Epoch: 2, Revision: 7}, Mode: ModeEnforce, Verified: true}
}

func TestActivationRequiresVerifiedEnforcement(t *testing.T) {
	active := enforcingFixture()
	unverified := active
	unverified.Verified = false
	for _, a := range []Activation{
		{}, unverified,
		{PolicyStamp: active.PolicyStamp, Mode: ModeShadow, Verified: true},
		{PolicyStamp: active.PolicyStamp, Mode: ModeInherit, Verified: true},
		{PolicyStamp: active.PolicyStamp, Mode: "future", Verified: true},
	} {
		for _, raw := range []Decision{
			UnknownDecision(ReasonTimeout),
			{Result: OutcomeWouldRefuse, Reason: ReasonControlHold, ClaimToken: "hold"},
		} {
			if got := resolveEnabled(a, active.PolicyStamp, raw); got != (Resolution{ModeShadow, ActionContinue}) {
				t.Errorf("activation %+v applied %s: %+v", a, raw.Result, got)
			}
		}
	}
}

func TestEnforcementRequiresCurrentEvidence(t *testing.T) {
	active := enforcingFixture()
	admit := DecisionFromVerdict(Verdict{Outcome: OutcomeAdmitted})
	for _, stamp := range []PolicyStamp{
		{}, {"b", 2, 7}, {"a", 1, 7}, {"a", 2, 6}, {"a", 2, 8},
	} {
		if got := resolveEnabled(active, stamp, admit); got != (Resolution{ModeEnforce, ActionDefer}) {
			t.Errorf("accepted mismatched stamp %+v: %+v", stamp, got)
		}
	}
	for _, stamp := range []PolicyStamp{{"", 2, 7}, {"a", 0, 7}, {"a", 2, 0}, {"a", -1, 7}, {"a", 2, -1}} {
		active.PolicyStamp = stamp
		if got := resolveEnabled(active, stamp, admit); got.Action != ActionDefer {
			t.Errorf("accepted invalid activation %+v: %+v", stamp, got)
		}
	}
}

func TestEnforcementDefersUncertainDecisions(t *testing.T) {
	active := enforcingFixture()
	for _, raw := range []Decision{
		{}, {Result: "future"}, UnknownDecision(ReasonTimeout),
		{Result: OutcomeWouldDefer, Reason: ReasonFloorStale},
		{Result: OutcomeNoEvidence, Reason: ReasonNone},
		{Result: OutcomeAdmitted, Reason: ReasonInvalidEvidence},
		{Result: OutcomeAdmitted, Reason: ReasonNone, ClaimToken: "unexpected"},
		{Result: OutcomeManualOverHold, Reason: ReasonNone},
		{Result: OutcomeWouldRefuse, Reason: ReasonControlHold},
		{Result: OutcomeWouldRefuse, Reason: ReasonTimeout, ClaimToken: "hold"},
	} {
		if got := resolveEnabled(active, active.PolicyStamp, raw); got != (Resolution{ModeEnforce, ActionDefer}) {
			t.Errorf("uncertain decision %+v resolved to %+v", raw, got)
		}
	}
}

func TestEnforcementPreservesVerifiedOriginAndHoldArbitration(t *testing.T) {
	now, effect, claim := admissionFixture()
	active := enforcingFixture()
	person := access("operator")
	agent := access("operator")
	agent.ClientId = "agent"
	for _, tc := range []struct {
		class   Class
		kind    Kind
		purpose Purpose
		result  Outcome
		action  Action
	}{
		{FromClaims(person, false), KindDirect, PurposeHold, OutcomeManualOverHold, ActionContinue},
		{FromClaims(person, false), KindBulk, PurposeHold, OutcomeWouldRefuse, ActionRefuse},
		{FromClaims(person, false), KindBulk, PurposeStanding, OutcomeAdmitted, ActionContinue},
		{FromClaims(agent, false), KindDirect, PurposeHold, OutcomeWouldRefuse, ActionRefuse},
		{FromClaims(nil, true), KindDirect, PurposeStanding, OutcomeWouldRefuse, ActionRefuse},
	} {
		effect.Stamp.Class, effect.Kind, claim.Purpose = tc.class, tc.kind, tc.purpose
		raw := DecisionFromVerdict(Admit(effect, []Claim{claim}, now))
		if got := resolveEnabled(active, active.PolicyStamp, raw); raw.Result != tc.result || got != (Resolution{ModeEnforce, tc.action}) {
			t.Errorf("%+v: raw %+v resolved to %+v", tc, raw, got)
		}
	}
}

// With the gate held open the boundary must reach the enabled evaluation, and with it closed
// the same inputs must never produce a refusal or a deferral.
func TestGateDelegatesToTheEnabledEvaluation(t *testing.T) {
	now, effect, claim := admissionFixture()
	active := enforcingFixture()
	raw := DecisionFromVerdict(Admit(effect, []Claim{claim}, now))
	require.Equal(t, OutcomeWouldRefuse, raw.Result)
	require.Equal(t, Resolution{ModeEnforce, ActionRefuse}, resolveGate(true, active, active.PolicyStamp, raw))
	require.Equal(t, Resolution{ModeEnforce, ActionDefer}, resolveGate(true, active, PolicyStamp{}, raw))
	require.Equal(t, Resolution{ModeShadow, ActionContinue}, resolveGate(false, active, active.PolicyStamp, raw))
}
