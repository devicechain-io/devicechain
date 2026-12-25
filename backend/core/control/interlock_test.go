// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package control

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestInterlockV1(t *testing.T) {
	active := enforcingFixture()
	now, _, _ := admissionFixture()
	rule := Interlock{Version: 1, Policy: active.PolicyStamp,
		Require: &Precondition{Fact: "idle", Want: true, MaxAge: time.Minute}}
	obs := Observation{Policy: rule.Policy, Device: "pump", Fact: "idle", At: now}
	judge := func(obs *Observation, at time.Time, result Outcome, reason Reason, action Action) Decision {
		t.Helper()
		d := rule.Check("a", "pump", obs, at)
		require.Equal(t, result, d.Result)
		require.Equal(t, reason, d.Reason)
		require.Equal(t, Resolution{ModeEnforce, action}, resolveGate(true, active, rule.Policy, d, at))
		// The switched-off build holds the same policy in SHADOW.
		want := Resolution{ModeShadow, ActionContinue}
		if Enforced {
			want = Resolution{ModeEnforce, action}
		}
		require.Equal(t, want, ResolveActionAt(active, rule.Policy, d, at))
		return d
	}
	judge(nil, now, OutcomeWouldDefer, ReasonObservationMissing, ActionDefer)
	judge(&obs, now.Add(-1), OutcomeWouldDefer, ReasonObservationStale, ActionDefer)
	judge(&obs, now.Add(time.Minute), OutcomeWouldDefer, ReasonObservationStale, ActionDefer)
	d := judge(&obs, now, OutcomeWouldRefuse, ReasonPreconditionFailed, ActionRefuse)
	require.Equal(t, ActionDefer, resolveEnabled(active, rule.Policy, d, now.Add(time.Minute)).Action)
	d.ClaimToken = "unrelated"
	require.Equal(t, ActionDefer, resolveEnabled(active, rule.Policy, d, now).Action)
	d.ClaimToken, d.ObservedAt = "", nil
	require.Equal(t, ActionDefer, resolveEnabled(active, rule.Policy, d, now).Action)
	obs.Value = true
	judge(&obs, now.Add(time.Minute-1), OutcomeAdmitted, ReasonNone, ActionContinue)
	for _, change := range []func(*Observation){
		func(o *Observation) { o.Device = "other" },
		func(o *Observation) { o.Fact = "hot" },
		func(o *Observation) { o.Policy.Revision++ },
		func(o *Observation) { o.Policy.Epoch++ },
		func(o *Observation) { o.Policy.Tenant = "other" },
		func(o *Observation) { o.At = time.Time{} },
	} {
		bad := obs
		change(&bad)
		judge(&bad, now, OutcomeWouldDefer, ReasonInterlockInvalid, ActionDefer)
	}
	rule.Version++
	judge(&obs, now, OutcomeWouldDefer, ReasonInterlockInvalid, ActionDefer)
	rule.Version, rule.Require = 1, nil
	judge(nil, now, OutcomeWouldDefer, ReasonInterlockInvalid, ActionDefer)
	for _, bad := range []EffectBudget{{"", 1, time.Minute}, {"a", 0, time.Minute}, {"a", 1, 0}} {
		rule.Budget = &bad
		judge(nil, now, OutcomeWouldDefer, ReasonInterlockInvalid, ActionDefer)
	}
}
