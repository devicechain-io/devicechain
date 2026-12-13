// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package control

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func enforcingFixture() Activation {
	return Activation{PolicyStamp: PolicyStamp{Tenant: "a", Epoch: 2, Revision: 7}, Mode: ModeEnforce, Verified: true}
}

func TestActivationRequiresVerifiedEnforcement(t *testing.T) {
	active := enforcingFixture()
	unverifiedShadow := Activation{PolicyStamp: active.PolicyStamp, Mode: ModeShadow}
	for _, a := range []Activation{
		{}, unverifiedShadow,
		{PolicyStamp: active.PolicyStamp, Mode: ModeShadow, Verified: true},
		{PolicyStamp: active.PolicyStamp, Mode: ModeInherit, Verified: true},
		{PolicyStamp: active.PolicyStamp, Mode: "future", Verified: true},
	} {
		for _, raw := range []Decision{
			UnknownDecision(ReasonTimeout),
			{Result: OutcomeWouldRefuse, Reason: ReasonControlHold, ClaimToken: "hold"},
		} {
			if got := resolveEnabled(a, active.PolicyStamp, raw, time.Time{}); got != (Resolution{ModeShadow, ActionContinue}) {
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
		if got := resolveEnabled(active, stamp, admit, time.Time{}); got != (Resolution{ModeEnforce, ActionDefer}) {
			t.Errorf("accepted mismatched stamp %+v: %+v", stamp, got)
		}
	}
	for _, stamp := range []PolicyStamp{{"", 2, 7}, {"a", 0, 7}, {"a", 2, 0}, {"a", -1, 7}, {"a", 2, -1}} {
		active.PolicyStamp = stamp
		if got := resolveEnabled(active, stamp, admit, time.Time{}); got.Action != ActionDefer {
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
		if got := resolveEnabled(active, active.PolicyStamp, raw, time.Time{}); got != (Resolution{ModeEnforce, ActionDefer}) {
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
		if got := resolveEnabled(active, active.PolicyStamp, raw, time.Time{}); raw.Result != tc.result || got != (Resolution{ModeEnforce, tc.action}) {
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
	require.Equal(t, Resolution{ModeEnforce, ActionRefuse}, resolveGate(true, active, active.PolicyStamp, raw, time.Time{}))
	require.Equal(t, Resolution{ModeEnforce, ActionDefer}, resolveGate(true, active, PolicyStamp{}, raw, time.Time{}))
	require.Equal(t, Resolution{ModeShadow, ActionContinue}, resolveGate(false, active, active.PolicyStamp, raw, time.Time{}))
}

// An enforcing tenant whose activation is not, or is no longer, verified has not become a
// shadow tenant. Nothing it presents may authorize the effect, and its requested mode alone
// may not refuse it either: every decision defers.
func TestUnverifiedEnforcementNeverAuthorizes(t *testing.T) {
	now, effect, claim := admissionFixture()
	unverified := enforcingFixture()
	unverified.Verified = false
	refuse := DecisionFromVerdict(Admit(effect, []Claim{claim}, now))
	require.Equal(t, OutcomeWouldRefuse, refuse.Result)
	for _, raw := range []Decision{
		DecisionFromVerdict(Verdict{Outcome: OutcomeAdmitted}),
		{Result: OutcomeManualOverHold, Reason: ReasonNone, ClaimToken: "hold"},
		refuse,
		UnknownDecision(ReasonTimeout),
	} {
		require.Equal(t, Resolution{ModeEnforce, ActionDefer},
			resolveGate(true, unverified, unverified.PolicyStamp, raw, now), "%+v", raw)
		require.Equal(t, Resolution{ModeShadow, ActionContinue},
			resolveGate(false, unverified, unverified.PolicyStamp, raw, now), "the closed gate still admits")
	}
}

// A decision past its ValidUntil is stale evidence: it neither authorizes nor refuses. Expiry is
// at ValidUntil itself, and a decision with a ValidUntil cannot be shown current without an
// instant to compare it with.
func TestExpiredDecisionNeverAuthorizes(t *testing.T) {
	now, effect, claim := admissionFixture()
	active := enforcingFixture()
	refuse := DecisionFromVerdict(Admit(effect, []Claim{claim}, now))
	until := now.Add(time.Minute)
	for _, raw := range []Decision{
		DecisionFromVerdict(Verdict{Outcome: OutcomeAdmitted}),
		{Result: OutcomeManualOverHold, Reason: ReasonNone, ClaimToken: "hold"},
		refuse,
	} {
		live := resolveGate(true, active, active.PolicyStamp, raw, now)
		require.NotEqual(t, ActionDefer, live.Action, "counterweight: undated evidence still decides")
		raw.ValidUntil = &until
		require.Equal(t, live, resolveGate(true, active, active.PolicyStamp, raw, until.Add(-time.Nanosecond)),
			"current evidence decides as before")
		for _, at := range []time.Time{until, until.Add(time.Second), {}} {
			require.Equal(t, Resolution{ModeEnforce, ActionDefer},
				resolveGate(true, active, active.PolicyStamp, raw, at), "%s at %v", raw.Result, at)
		}
	}
}

// Evidence observed after the effect instant was not available when the effect was decided: a
// hold that ended in between must not be skipped by a later admission. An observation at the
// instant itself is current, and without an instant the order cannot be shown.
func TestEvidenceObservedAfterTheEffectNeverDecides(t *testing.T) {
	now, effect, claim := admissionFixture()
	active := enforcingFixture()
	refuse := DecisionFromVerdict(Admit(effect, []Claim{claim}, now))
	until := now.Add(time.Minute)
	for _, raw := range []Decision{
		DecisionFromVerdict(Verdict{Outcome: OutcomeAdmitted}),
		{Result: OutcomeManualOverHold, Reason: ReasonNone, ClaimToken: "hold"},
		refuse,
	} {
		live := resolveGate(true, active, active.PolicyStamp, raw, now)
		require.NotEqual(t, ActionDefer, live.Action, "counterweight: unobserved evidence still decides")
		raw.ValidUntil = &until
		for _, observed := range []time.Time{now, now.Add(-time.Second)} {
			raw.ObservedAt = &observed
			require.Equal(t, live, resolveGate(true, active, active.PolicyStamp, raw, now),
				"%s observed at or before the effect decides as before", raw.Result)
		}
		for _, observed := range []time.Time{now.Add(time.Nanosecond), now.Add(2 * time.Second)} {
			raw.ObservedAt = &observed
			require.Equal(t, Resolution{ModeEnforce, ActionDefer},
				resolveGate(true, active, active.PolicyStamp, raw, now), "%s observed after the effect", raw.Result)
			require.Equal(t, Resolution{ModeShadow, ActionContinue},
				resolveGate(false, active, active.PolicyStamp, raw, now), "the closed gate still admits")
		}
		raw.ObservedAt, raw.ValidUntil = &now, nil
		require.Equal(t, Resolution{ModeEnforce, ActionDefer},
			resolveGate(true, active, active.PolicyStamp, raw, time.Time{}), "%s with no effect instant", raw.Result)
	}
}
