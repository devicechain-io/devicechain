// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package control

import "time"

// PolicyStamp identifies the tenant policy under which evidence was obtained.
type PolicyStamp struct {
	Tenant   string
	Epoch    int64
	Revision int64
}

// Activation is the independently verified policy at the effect boundary.
// A requested mode or a readiness observation cannot establish verification.
type Activation struct {
	PolicyStamp
	Mode     Mode
	Verified bool
}

// Resolution keeps the effective mode and action separate from the raw decision.
type Resolution struct {
	Mode   Mode
	Action Action
}

// ResolveAction is ResolveActionAt with no effect instant: a decision that carries a
// ValidUntil or an ObservedAt cannot be shown current, so under enforcement it defers.
func ResolveAction(active Activation, evidence PolicyStamp, raw Decision) Resolution {
	return ResolveActionAt(active, evidence, raw, time.Time{})
}

// ResolveActionAt is the only build gate for control admission. Evidence must
// belong to the current tenant, activation epoch and policy revision, must have
// been observed no later than the effect instant at, which the caller supplies,
// and must still be valid at it.
func ResolveActionAt(active Activation, evidence PolicyStamp, raw Decision, at time.Time) Resolution {
	return resolveGate(Enforced, active, evidence, raw, at)
}

// resolveGate takes the build gate as a value so a test can hold it open; ResolveActionAt is
// the only reader of the constant.
func resolveGate(open bool, active Activation, evidence PolicyStamp, raw Decision, at time.Time) Resolution {
	if !open {
		return Resolution{ModeShadow, ActionContinue}
	}
	return resolveEnabled(active, evidence, raw, at)
}

// resolveEnabled is exercised with isolated fixtures while the gate is closed.
func resolveEnabled(active Activation, evidence PolicyStamp, raw Decision, at time.Time) Resolution {
	if active.Mode != ModeEnforce {
		return Resolution{ModeShadow, ActionContinue}
	}
	// An ENFORCE whose activation is not (or is no longer) verified is not a shadow
	// tenant: it is one whose enforcement cannot be shown, and that must not
	// authorize the effect. A requested mode still cannot establish a refusal.
	if !active.Verified {
		return Resolution{ModeEnforce, ActionDefer}
	}
	if active.Tenant == "" || active.Epoch <= 0 || active.Revision <= 0 || active.PolicyStamp != evidence {
		return Resolution{ModeEnforce, ActionDefer}
	}
	// Expired evidence neither authorizes nor refuses. Expiry is at ValidUntil itself,
	// and an unknown instant cannot show it has not passed.
	if raw.ValidUntil != nil && (at.IsZero() || !at.Before(*raw.ValidUntil)) {
		return Resolution{ModeEnforce, ActionDefer}
	}
	// Evidence observed after the effect instant was not there to decide the effect: a hold
	// that ended in between would be skipped. An observation at the instant itself is current,
	// and an unknown (zero) instant precedes every observation, so it cannot show one came first.
	if raw.ObservedAt != nil && raw.ObservedAt.After(at) {
		return Resolution{ModeEnforce, ActionDefer}
	}
	switch raw.Result {
	case OutcomeAdmitted:
		if raw.Reason == ReasonNone && raw.ClaimToken == "" {
			return Resolution{ModeEnforce, ActionContinue}
		}
	case OutcomeManualOverHold:
		if raw.Reason == ReasonNone && raw.ClaimToken != "" {
			return Resolution{ModeEnforce, ActionContinue}
		}
	case OutcomeWouldRefuse:
		if raw.Reason == ReasonPreconditionFailed && raw.ClaimToken == "" &&
			raw.ObservedAt != nil && !raw.ObservedAt.IsZero() && raw.ValidUntil != nil {
			return Resolution{ModeEnforce, ActionRefuse}
		}
		if (raw.Reason == ReasonControlHold || raw.Reason == ReasonControlClaim) && raw.ClaimToken != "" {
			return Resolution{ModeEnforce, ActionRefuse}
		}
	}
	// Unknown, missing, stale or malformed evidence cannot authorize the
	// effect or establish a terminal refusal.
	return Resolution{ModeEnforce, ActionDefer}
}
