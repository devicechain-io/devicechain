// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package control

import "time"

const (
	ReasonPreconditionFailed Reason = "PRECONDITION_FAILED"
	ReasonObservationMissing Reason = "OBSERVATION_MISSING"
	ReasonObservationStale   Reason = "OBSERVATION_STALE"
	ReasonEffectBudgetFull   Reason = "EFFECT_BUDGET_FULL"
	ReasonInterlockInvalid   Reason = "INTERLOCK_INVALID"
	ReasonBudgetUnavailable  Reason = "EFFECT_BUDGET_UNAVAILABLE"
)

// InterlockV1 checks one boolean fact and/or a concurrent effect limit.
// The owner selects the rule, never the command or bulk request.
const InterlockV1 = 1

type Interlock struct {
	Version int
	Policy  PolicyStamp
	Require *Precondition
	Budget  *EffectBudget
}

type Precondition struct {
	Fact   string
	Want   bool
	MaxAge time.Duration
}

type Observation struct {
	Policy PolicyStamp
	Device string
	Fact   string
	Value  bool
	At     time.Time
}

// EffectBudget is shared by all replicas of an effect owner within a
// (tenant, scope). A retry holds the original slot until release or expiry.
type EffectBudget struct {
	Scope string
	Limit int
	TTL   time.Duration
}

func InterlockDefer(reason Reason) Decision {
	return Decision{Result: OutcomeWouldDefer, Reason: reason}
}

// Check evaluates the policy before touching capacity. Only a fresh, matching
// observation can prove a failure. The freshness interval is half open.
func (i Interlock) Check(tenant, device string, obs *Observation, at time.Time) Decision {
	invalid := InterlockDefer(ReasonInterlockInvalid)
	if i.Version != InterlockV1 || tenant == "" || i.Policy.Tenant != tenant ||
		i.Policy.Epoch <= 0 || i.Policy.Revision <= 0 || device == "" || at.IsZero() ||
		(i.Require == nil && i.Budget == nil) {
		return invalid
	}
	if b := i.Budget; b != nil && (b.Scope == "" || b.Limit <= 0 || b.TTL <= 0) {
		return invalid
	}
	d := Decision{Result: OutcomeAdmitted, Reason: ReasonNone}
	p := i.Require
	if p == nil {
		return d
	}
	if p.Fact == "" || p.MaxAge <= 0 {
		return invalid
	}
	if obs == nil {
		return InterlockDefer(ReasonObservationMissing)
	}
	if obs.Policy != i.Policy || obs.Device != device || obs.Fact != p.Fact || obs.At.IsZero() {
		return invalid
	}
	until := obs.At.Add(p.MaxAge)
	if obs.At.After(at) || !at.Before(until) {
		return InterlockDefer(ReasonObservationStale)
	}
	observed := obs.At
	d.ObservedAt, d.ValidUntil = &observed, &until
	if obs.Value != p.Want {
		d.Result, d.Reason = OutcomeWouldRefuse, ReasonPreconditionFailed
	}
	return d
}
