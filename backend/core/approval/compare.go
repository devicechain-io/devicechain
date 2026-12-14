// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package approval

import (
	"math/big"
	"time"

	"github.com/devicechain-io/dc-microservice/ledger"
)

// Change is how requested terms relate to approved ones: core/ledger's policy order, applied to
// every dimension of the envelope.
type Change = ledger.PolicyChange

// Compare relates requested terms to approved ones. Every dimension is compared on its own and
// the answers combine: any INCOMPARABLE dimension, or one NARROWER and another WIDER, makes the
// whole INCOMPARABLE; otherwise any WIDER makes it WIDER, any NARROWER makes it NARROWER.
// A tighter approval prerequisite is INCOMPARABLE because the earlier approval may not satisfy it.
//
// Identity is not a dimension: terms for another tenant, area, kind, subject or proposer, or with
// a different subject digest or a different shown evidence, are INCOMPARABLE, because an approval
// of one thing is never an approval of another. Invalid terms on either side are INCOMPARABLE.
func Compare(approved, requested Terms) Change {
	if Validate(approved) != nil || Validate(requested) != nil {
		return ledger.PolicyIncomparable
	}
	if approved.Tenant != requested.Tenant || approved.Area != requested.Area ||
		approved.Kind != requested.Kind || approved.Subject != requested.Subject ||
		approved.Proposer != requested.Proposer ||
		approved.Evidence.ShownDigest != requested.Evidence.ShownDigest {
		return ledger.PolicyIncomparable
	}
	return combine(
		compareTarget(approved.Scope.Target, requested.Scope.Target),
		compareInt(approved.Scope.Count, requested.Scope.Count),
		compareInt(approved.Scope.MaxDevices, requested.Scope.MaxDevices),
		compareSubset(approved.Scope.Points, requested.Scope.Points),
		compareInt(int64(approved.OriginClassMax.Rank()), int64(requested.OriginClassMax.Rank())),
		compareInt(int64(approved.Impact.rank()), int64(requested.Impact.rank())),
		compareSubset(approved.Bounds.Kinds, requested.Bounds.Kinds),
		compareValues(approved.Bounds.Values, requested.Bounds.Values, requested.Scope.Points),
		ledger.StrictPolicyOrder{}.Compare(approved.Bounds.Safety, requested.Bounds.Safety),
		compareInt(approved.Bounds.MaxLinesPerOperation, requested.Bounds.MaxLinesPerOperation),
		compareInt(approved.Bounds.MaxOperationsOpen, requested.Bounds.MaxOperationsOpen),
		compareRate(approved.Rate, requested.Rate),
		compareExpiry(approved.Expiry, requested.Expiry),
		compareStepApprovalLife(approved, requested),
		compareConfirmation(approved, requested),
		compareApprovers(approved.Approvers, requested.Approvers),
		compareConditions(approved.Conditions, requested.Conditions),
		prerequisiteChange(invert(compareSubset(approved.Evidence.Required, requested.Evidence.Required))),
	)
}

// Reusable reports whether an approval of earlier terms stands for terms related by c. Only
// SAME and NARROWER reuse an approval.
func Reusable(c Change) bool {
	return c == ledger.PolicySame || c == ledger.PolicyNarrower
}

func combine(changes ...Change) Change {
	narrower, wider := false, false
	for _, c := range changes {
		switch c {
		case ledger.PolicySame:
		case ledger.PolicyNarrower:
			narrower = true
		case ledger.PolicyWider:
			wider = true
		default:
			return ledger.PolicyIncomparable
		}
	}
	switch {
	case narrower && wider:
		return ledger.PolicyIncomparable
	case wider:
		return ledger.PolicyWider
	case narrower:
		return ledger.PolicyNarrower
	}
	return ledger.PolicySame
}

func invert(c Change) Change {
	switch c {
	case ledger.PolicyNarrower:
		return ledger.PolicyWider
	case ledger.PolicyWider:
		return ledger.PolicyNarrower
	}
	return c
}

// prerequisiteChange requires a fresh approval when an approval prerequisite tightens.
func prerequisiteChange(c Change) Change {
	if c == ledger.PolicyNarrower {
		return ledger.PolicyIncomparable
	}
	return c
}

// compareInt relates two ceilings: a lower one is NARROWER.
func compareInt(approved, requested int64) Change {
	switch {
	case requested < approved:
		return ledger.PolicyNarrower
	case requested > approved:
		return ledger.PolicyWider
	}
	return ledger.PolicySame
}

// compareLimit relates two optional ceilings, where nil is no ceiling.
func compareLimit(approved, requested *int64) Change {
	switch {
	case approved == nil && requested == nil:
		return ledger.PolicySame
	case requested == nil:
		return ledger.PolicyWider
	case approved == nil:
		return ledger.PolicyNarrower
	}
	return compareInt(*approved, *requested)
}

// compareSubset relates two allowance sets: a proper subset is NARROWER, a proper superset
// WIDER, and two sets that each hold something the other lacks are INCOMPARABLE.
func compareSubset(approved, requested []string) Change {
	missing, extra := false, false
	for _, r := range requested {
		if !contains(approved, r) {
			extra = true
		}
	}
	for _, a := range approved {
		if !contains(requested, a) {
			missing = true
		}
	}
	switch {
	case missing && extra:
		return ledger.PolicyIncomparable
	case extra:
		return ledger.PolicyWider
	case missing:
		return ledger.PolicyNarrower
	}
	return ledger.PolicySame
}

// compareTarget requires the same kind and reference. Explicit member sets can show a subset;
// a member digest alone can only show equality.
func compareTarget(approved, requested Target) Change {
	if approved.Kind != requested.Kind || approved.Ref != requested.Ref {
		return ledger.PolicyIncomparable
	}
	if approved.MemberDigest == requested.MemberDigest &&
		compareSubset(approved.Members, requested.Members) == ledger.PolicySame {
		return ledger.PolicySame
	}
	if len(approved.Members) > 0 && len(requested.Members) > 0 {
		c := compareSubset(approved.Members, requested.Members)
		if c == ledger.PolicySame && approved.MemberDigest != "" && requested.MemberDigest != "" &&
			approved.MemberDigest != requested.MemberDigest {
			// The same members under two digests: the terms disagree about what the set is. A
			// digest supplied on only one side adds metadata and names no other set.
			return ledger.PolicyIncomparable
		}
		return c
	}
	return ledger.PolicyIncomparable
}

// compareValues relates the value bounds. A bound on a point the requested scope no longer
// reaches is moot: the point comparison already says the scope narrowed.
func compareValues(approved, requested map[string]ValueBound, requestedPoints []string) Change {
	var changes []Change
	for point, a := range approved {
		r, ok := requested[point]
		if !ok && !contains(requestedPoints, point) {
			continue
		}
		if !ok {
			changes = append(changes, ledger.PolicyWider) // the bound was dropped
			continue
		}
		changes = append(changes, compareBound(a, r))
	}
	for point := range requested {
		if _, ok := approved[point]; !ok {
			changes = append(changes, ledger.PolicyNarrower) // a bound was added
		}
	}
	return combine(changes...)
}

func compareBound(approved, requested ValueBound) Change {
	if (len(approved.Enum) > 0) != (len(requested.Enum) > 0) {
		return ledger.PolicyIncomparable
	}
	if len(approved.Enum) > 0 {
		return compareSubset(approved.Enum, requested.Enum)
	}
	alo, ahi, err1 := approved.rangeRats()
	rlo, rhi, err2 := requested.rangeRats()
	if err1 != nil || err2 != nil {
		return ledger.PolicyIncomparable
	}
	return combine(compareEdge(alo, rlo, true), compareEdge(ahi, rhi, false))
}

// compareEdge relates one edge of two ranges, where nil is open. A raised minimum or a lowered
// maximum is NARROWER.
func compareEdge(approved, requested *big.Rat, isMin bool) Change {
	switch {
	case approved == nil && requested == nil:
		return ledger.PolicySame
	case requested == nil:
		return ledger.PolicyWider
	case approved == nil:
		return ledger.PolicyNarrower
	}
	cmp := requested.Cmp(approved)
	if !isMin {
		cmp = -cmp
	}
	switch {
	case cmp > 0:
		return ledger.PolicyNarrower
	case cmp < 0:
		return ledger.PolicyWider
	}
	return ledger.PolicySame
}

func compareRate(approved, requested *Rate) Change {
	switch {
	case approved == nil && requested == nil:
		return ledger.PolicySame
	case approved == nil || requested == nil:
		return ledger.PolicyIncomparable
	case approved.PeriodSeconds != requested.PeriodSeconds:
		return ledger.PolicyIncomparable
	}
	return combine(
		compareLimit(approved.MaxLinesPerPeriod, requested.MaxLinesPerPeriod),
		compareLimit(approved.MaxOperationsPerPeriod, requested.MaxOperationsPerPeriod),
		compareLimit(approved.MaxActuationsPerDevicePerDay, requested.MaxActuationsPerDevicePerDay),
	)
}

// compareExpiry distinguishes the effect window from the window in which approvals count.
func compareExpiry(approved, requested Expiry) Change {
	return combine(
		compareTime(approved.ExpiresAt, requested.ExpiresAt),
		prerequisiteChange(compareTime(approved.ApproveBy, requested.ApproveBy)),
		prerequisiteChange(invert(compareTime(approved.RequestedAt, requested.RequestedAt))),
		compareStart(approved, requested),
	)
}

// compareTime relates two end times: an earlier end is NARROWER.
func compareTime(approved, requested time.Time) Change {
	switch {
	case requested.Before(approved):
		return ledger.PolicyNarrower
	case requested.After(approved):
		return ledger.PolicyWider
	}
	return ledger.PolicySame
}

func compareStart(approved, requested Expiry) Change {
	start := ledger.PolicySame
	switch {
	case approved.NotBefore == nil && requested.NotBefore == nil:
	case requested.NotBefore == nil:
		start = ledger.PolicyWider
	case approved.NotBefore == nil:
		start = ledger.PolicyNarrower
	case requested.NotBefore.After(*approved.NotBefore):
		start = ledger.PolicyNarrower
	case requested.NotBefore.Before(*approved.NotBefore):
		start = ledger.PolicyWider
	}
	return start
}

// compareApprovers treats more approvers, more authorities, a younger step-up or disallowing
// self-approval as tighter approval prerequisites.
func compareApprovers(approved, requested Approvers) Change {
	self := ledger.PolicySame
	if approved.SelfRule != requested.SelfRule {
		if requested.SelfRule == SelfNever {
			self = ledger.PolicyNarrower
		} else {
			self = ledger.PolicyWider
		}
	}
	return combine(
		prerequisiteChange(invert(compareInt(int64(approved.Required), int64(requested.Required)))),
		prerequisiteChange(invert(compareSubset(approved.Authorities, requested.Authorities))),
		prerequisiteChange(compareInt(approved.StepUpMaxAgeSeconds, requested.StepUpMaxAgeSeconds)),
		prerequisiteChange(self),
	)
}

// compareConditions: an added condition, or a shorter evidence age, is NARROWER.
func compareConditions(approved, requested []Condition) Change {
	byName := map[string]int64{}
	for _, c := range requested {
		byName[c.Name] = c.MaxAgeSeconds
	}
	var changes []Change
	for _, a := range approved {
		r, ok := byName[a.Name]
		if !ok {
			changes = append(changes, ledger.PolicyWider)
			continue
		}
		changes = append(changes, compareInt(a.MaxAgeSeconds, r))
		delete(byName, a.Name)
	}
	for range byName {
		changes = append(changes, ledger.PolicyNarrower)
	}
	return combine(changes...)
}

// compareStepApprovalLife: an executor step encodes how long one approval stands as the time from
// its approval deadline to its expiry, so a shorter life is a tighter prerequisite, not a narrower
// effect window.
func compareStepApprovalLife(approved, requested Terms) Change {
	if requested.Kind != KindExecutorStep {
		return ledger.PolicySame
	}
	// Core caps one approval's life, so a longer recorded span is the same life.
	a := min(approved.Expiry.ExpiresAt.Sub(approved.Expiry.ApproveBy), ExecutorStepApprovalLife)
	r := min(requested.Expiry.ExpiresAt.Sub(requested.Expiry.ApproveBy), ExecutorStepApprovalLife)
	if r < a {
		return ledger.PolicyIncomparable
	}
	return ledger.PolicySame
}

// compareConfirmation: a sole administrator's typed confirmation names the scope count and the
// effect kinds, so when the requested terms allow self-approval before their approval deadline
// (after the cooling-off) and that text changed, an earlier
// self-approval does not carry over.
func compareConfirmation(approved, requested Terms) Change {
	if requested.Approvers.SelfRule != SelfNever &&
		requested.Expiry.ApproveBy.After(requested.Expiry.RequestedAt.Add(CoolingOff)) &&
		ExpectedConfirmation(approved) != ExpectedConfirmation(requested) {
		return ledger.PolicyIncomparable
	}
	return ledger.PolicySame
}
