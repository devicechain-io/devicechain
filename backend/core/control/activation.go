// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package control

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

// ResolveAction is the only build gate for control admission. Evidence must
// belong to the current tenant, activation epoch and policy revision.
func ResolveAction(active Activation, evidence PolicyStamp, raw Decision) Resolution {
	return resolveGate(Enforced, active, evidence, raw)
}

// resolveGate takes the build gate as a value so a test can hold it open; ResolveAction is
// the only reader of the constant.
func resolveGate(open bool, active Activation, evidence PolicyStamp, raw Decision) Resolution {
	if !open {
		return Resolution{ModeShadow, ActionContinue}
	}
	return resolveEnabled(active, evidence, raw)
}

// resolveEnabled is exercised with isolated fixtures while the gate is closed.
func resolveEnabled(active Activation, evidence PolicyStamp, raw Decision) Resolution {
	if !active.Verified || active.Mode != ModeEnforce {
		return Resolution{ModeShadow, ActionContinue}
	}
	if active.Tenant == "" || active.Epoch <= 0 || active.Revision <= 0 || active.PolicyStamp != evidence {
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
		if (raw.Reason == ReasonControlHold || raw.Reason == ReasonControlClaim) && raw.ClaimToken != "" {
			return Resolution{ModeEnforce, ActionRefuse}
		}
	}
	// Unknown, missing, stale or malformed evidence cannot authorize the
	// effect or establish a terminal refusal.
	return Resolution{ModeEnforce, ActionDefer}
}
