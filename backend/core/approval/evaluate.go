// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package approval

import (
	"fmt"
	"strings"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
)

// Truth is a three-valued answer. The zero value is Unknown, so an answer nobody wrote down is
// never read as yes.
type Truth int

const (
	Unknown Truth = iota
	Yes
	No
)

// ApproverKey names one approval's sign-in.
type ApproverKey struct {
	Principal string
	Sid       string
}

// ConditionAnswer is a condition's evaluation and when its evidence was observed.
type ConditionAnswer struct {
	Holds      Truth
	ObservedAt time.Time
}

// Answers are fresh answers the caller obtained OUTSIDE any lock, uncached. Evaluate makes no
// call of its own.
type Answers struct {
	// Approvers says, per approval's sign-in, whether user-management still answers that it stands:
	// the identity enabled at the same incarnation, the sign-in open, the authorities and the
	// membership held.
	Approvers map[ApproverKey]Truth
	// EligibleApprovers is how many eligible approvers user-management counts for the tenant,
	// or nil when it was not asked or did not answer. Only self-approval reads it.
	EligibleApprovers *int
	// Grantee says whether the proposer still stands.
	Grantee Truth
	// Conditions answers each named condition.
	Conditions map[string]ConditionAnswer
	// FenceOpen says whether the kill fence is open. Only AGENT envelopes read it.
	FenceOpen Truth
	// LeaseDeadline is when the caller's answers stop being good enough to act on.
	LeaseDeadline time.Time
}

// Request is the effect about to commit.
type Request struct {
	// EffectKind is the kind of effect, for example config.set.
	EffectKind  string
	OriginClass control.Class
	Lines       int64
	Devices     int64
	// Values maps each point written to its value, as a plain decimal or an enum member.
	Values map[string]string
	// OpenOperations counts the operations open under this envelope, this one included.
	OpenOperations int64
	// Usage is the STANDING envelope's use in the current period, this request included.
	Usage Usage
}

// Usage is a STANDING envelope's counters for the current period.
type Usage struct {
	LinesThisPeriod       int64
	OperationsThisPeriod  int64
	MaxActuationsOnDevice int64
}

// Outcome is Evaluate's verdict.
type Outcome string

const (
	// Admit lets the effect commit before Deadline.
	Admit Outcome = "ADMIT"
	// Hold waits: an answer is missing or stale, never a pass.
	Hold Outcome = "HOLD"
	// Refuse is a definite no.
	Refuse Outcome = "REFUSE"
)

// Decision is Evaluate's answer.
type Decision struct {
	Outcome  Outcome
	Code     Code
	Detail   string
	Deadline time.Time
}

func hold(code Code, format string, args ...any) Decision {
	return Decision{Outcome: Hold, Code: code, Detail: fmt.Sprintf(format, args...)}
}

func refuse(code Code, format string, args ...any) Decision {
	return Decision{Outcome: Refuse, Code: code, Detail: fmt.Sprintf(format, args...)}
}

// Evaluate decides whether the effect req may commit under env, given answers obtained outside
// any lock, at now. It is the one decision every kind calls: at each batch boundary for fleet and
// intent operations, at the commit point for one-time single effects.
//
// A definite no refuses; a missing, unknown or stale answer holds; an effect outside the terms
// refuses. An admission carries the earliest deadline any of its inputs allows, and the caller's
// in-transaction check is then only `now < Deadline`.
func Evaluate(env Envelope, req Request, ans Answers, now time.Time) Decision {
	t := env.Terms
	if err := Validate(t); err != nil {
		return refuse(CodeOf(err), "%v", err)
	}
	consumption, _ := t.Kind.Consumption()
	switch env.State {
	case StateApproved:
		if consumption != OneTime {
			return refuse(CodeInvalidEnvelope, "a STANDING envelope is ACTIVE, not APPROVED")
		}
	case StateActive:
		if consumption != Standing {
			return refuse(CodeInvalidEnvelope, "a ONE_TIME envelope is APPROVED, not ACTIVE")
		}
	case StateConsumed:
		return refuse(CodeAlreadyConsumed, "the approval was already used")
	case StateRevoked:
		return refuse(CodeEnvelopeRevoked, "the approval was revoked")
	case StateExpired:
		return refuse(CodeEnvelopeExpired, "the approval expired")
	case StateRequested, StateRejected, StateRefused:
		return refuse(CodeNotApproved, "the envelope is %s", env.State)
	default:
		return refuse(CodeInvalidEnvelope, "unknown state %q", env.State)
	}
	if !now.Before(t.Expiry.ExpiresAt) {
		return refuse(CodeEnvelopeExpired, "the approval expired at %s", t.Expiry.ExpiresAt.UTC().Format(time.RFC3339))
	}
	if t.Expiry.NotBefore != nil && now.Before(*t.Expiry.NotBefore) {
		return hold(CodeNotYetValid, "the approval starts at %s", t.Expiry.NotBefore.UTC().Format(time.RFC3339))
	}
	if t.Proposer.Class == ProposerAgent {
		switch ans.FenceOpen {
		case No:
			return refuse(CodeFenceClosed, "the kill fence is closed")
		case Unknown:
			return hold(CodeAuthorityUnavailable, "the kill fence did not answer")
		}
	}
	if d, ok := checkBounds(t, req); !ok {
		return d
	}

	// Approvals: what stands locally first, then what user-management still answers for.
	counted := countable(env, ans, now)
	if len(counted) < t.Approvers.Required {
		if unknownSelf(env, ans, now) && len(counted)+1 >= t.Approvers.Required {
			return hold(CodeAuthorityUnavailable, "the eligible-approver count did not answer")
		}
		return refuse(CodeNotApproved, "%d of %d required approvals stand", len(counted), t.Approvers.Required)
	}
	standing, unknown := 0, 0
	for _, a := range counted {
		switch ans.Approvers[ApproverKey{a.Principal, a.Sid}] {
		case Yes:
			standing++
		case Unknown:
			unknown++
		}
	}
	if standing < t.Approvers.Required {
		if standing+unknown >= t.Approvers.Required {
			return hold(CodeAuthorityUnavailable, "an approver's standing did not answer")
		}
		return refuse(CodeAuthorityRevoked, "an approver no longer stands")
	}
	switch ans.Grantee {
	case No:
		return refuse(CodeAuthorityRevoked, "the proposer no longer stands")
	case Unknown:
		return hold(CodeAuthorityUnavailable, "the proposer's standing did not answer")
	}

	if ans.LeaseDeadline.IsZero() {
		return hold(CodeAuthorityUnavailable, "the answers carry no lease deadline")
	}
	deadline := ans.LeaseDeadline
	if t.Expiry.ExpiresAt.Before(deadline) {
		deadline = t.Expiry.ExpiresAt
	}
	for _, c := range t.Conditions {
		a, ok := ans.Conditions[c.Name]
		if !ok || a.Holds == Unknown || a.ObservedAt.IsZero() {
			return hold(CodeConditionStale, "condition %s did not answer", c.Name)
		}
		stale := a.ObservedAt.Add(time.Duration(c.MaxAgeSeconds) * time.Second)
		if !now.Before(stale) {
			return hold(CodeConditionStale, "condition %s's evidence is too old", c.Name)
		}
		if a.Holds == No {
			return hold(CodeConditionUnmet, "condition %s does not hold", c.Name)
		}
		if stale.Before(deadline) {
			deadline = stale
		}
	}
	if t.Kind == KindExecutorStep {
		// One approval per step, standing for a bounded time after it was given.
		for _, a := range counted {
			if end := a.At.Add(ExecutorStepApprovalLife); end.Before(deadline) {
				deadline = end
			}
		}
	}
	if !now.Before(deadline) {
		return hold(CodeAuthorityUnavailable, "the answers expired before they could be used")
	}
	return Decision{Outcome: Admit, Deadline: deadline}
}

func checkBounds(t Terms, req Request) (Decision, bool) {
	out := func(format string, args ...any) (Decision, bool) {
		return refuse(CodeOutsideEnvelope, format, args...), false
	}
	switch {
	case !contains(t.Bounds.Kinds, req.EffectKind):
		return out("effect kind %q is not approved", req.EffectKind)
	case !req.OriginClass.Valid() || req.OriginClass.Rank() > t.OriginClassMax.Rank():
		return out("origin class %q is above %s", req.OriginClass, t.OriginClassMax)
	case req.Lines < 0 || req.Lines > t.Bounds.MaxLinesPerOperation:
		return out("%d lines exceed %d", req.Lines, t.Bounds.MaxLinesPerOperation)
	case req.Devices < 0 || req.Devices > t.Scope.MaxDevices:
		return out("%d devices exceed %d", req.Devices, t.Scope.MaxDevices)
	case req.OpenOperations < 1 || req.OpenOperations > t.Bounds.MaxOperationsOpen:
		return out("%d open operations exceed %d", req.OpenOperations, t.Bounds.MaxOperationsOpen)
	}
	for point, value := range req.Values {
		if !contains(t.Scope.Points, point) {
			return out("point %q is not approved", point)
		}
		vb, bounded := t.Bounds.Values[point]
		if bounded && !vb.admits(value) {
			return out("the value for %q is outside its bound", point)
		}
	}
	if r := t.Rate; r != nil {
		for _, c := range []struct {
			used  int64
			limit *int64
			what  string
		}{
			{req.Usage.LinesThisPeriod, r.MaxLinesPerPeriod, "lines this period"},
			{req.Usage.OperationsThisPeriod, r.MaxOperationsPerPeriod, "operations this period"},
			{req.Usage.MaxActuationsOnDevice, r.MaxActuationsPerDevicePerDay, "actuations on one device today"},
		} {
			if c.used < 0 || (c.limit != nil && c.used > *c.limit) {
				return out("%d %s exceed the rate", c.used, c.what)
			}
		}
	}
	return Decision{}, true
}

func (vb ValueBound) admits(value string) bool {
	if vb.Enum != nil {
		return contains(vb.Enum, value)
	}
	v, err := parseDecimal(value)
	if err != nil {
		return false
	}
	lo, hi, err := vb.rangeRats()
	if err != nil {
		return false
	}
	return (lo == nil || v.Cmp(lo) >= 0) && (hi == nil || v.Cmp(hi) <= 0)
}

// ExpectedConfirmation is what a sole administrator types to approve their own request: the
// scope count and the effect kinds, for example "1240 config.set". It is not a word anyone can
// type without reading.
func ExpectedConfirmation(t Terms) string {
	return fmt.Sprintf("%d %s", t.Scope.Count, strings.Join(sortedSet(t.Bounds.Kinds), ","))
}

// countable returns the approvals that stand locally: one per principal, from a person, bound
// to a sign-in, given inside the request window, on a second factor inside the step-up age, and
// never the proposer unless the self-approval rule admits them. Whether user-management still
// answers for each is decided by the caller of countable.
func countable(env Envelope, ans Answers, now time.Time) []Approval {
	var out []Approval
	seen := map[string]bool{}
	for _, a := range env.Approvals {
		if seen[a.Principal] || !locallyValid(env.Terms, a, now) {
			continue
		}
		if a.Principal == env.Terms.Proposer.Principal {
			if selfAdmitted(env.Terms, a, ans, now) != Yes {
				continue
			}
		} else if a.SelfApproved {
			continue // only the proposer approves their own request
		}
		seen[a.Principal] = true
		out = append(out, a)
	}
	return out
}

// unknownSelf reports whether a self-approval would count but for an unanswered eligible-approver
// count, so the caller holds rather than refuses.
func unknownSelf(env Envelope, ans Answers, now time.Time) bool {
	for _, a := range env.Approvals {
		if a.Principal == env.Terms.Proposer.Principal && locallyValid(env.Terms, a, now) &&
			selfAdmitted(env.Terms, a, ans, now) == Unknown {
			return true
		}
	}
	return false
}

func locallyValid(t Terms, a Approval, now time.Time) bool {
	if a.Principal == "" || a.Sid == "" || a.Class != ProposerPerson || a.StepUpAt == nil {
		return false
	}
	if a.At.Before(t.Expiry.RequestedAt) || a.At.After(t.Expiry.ApproveBy) || a.At.After(now) {
		return false
	}
	if a.StepUpAt.After(a.At) || a.At.Sub(*a.StepUpAt) > time.Duration(t.Approvers.StepUpMaxAgeSeconds)*time.Second {
		return false
	}
	if t.Kind == KindExecutorStep && !now.Before(a.At.Add(ExecutorStepApprovalLife)) {
		return false
	}
	return true
}

// selfAdmitted is the SOLE_ADMIN_COOLING_OFF rule for the proposer's own approval a. Validate
// already refused the rule for an AGENT proposer, two required approvers, DESTRUCTIVE impact and
// a SAFETY or EMERGENCY class.
func selfAdmitted(t Terms, a Approval, ans Answers, _ time.Time) Truth {
	if t.Approvers.SelfRule != SelfSoleAdminCoolingOff || t.Approvers.Required != 1 || !a.SelfApproved {
		return No
	}
	if a.At.Before(t.Expiry.RequestedAt.Add(CoolingOff)) {
		return No
	}
	if a.Confirmation != ExpectedConfirmation(t) {
		return No
	}
	if ans.EligibleApprovers == nil {
		return Unknown
	}
	if *ans.EligibleApprovers != 1 {
		return No
	}
	return Yes
}
