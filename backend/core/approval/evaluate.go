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
// never read as yes, and any value other than Yes and No reads as Unknown.
type Truth int

const (
	Unknown Truth = iota
	Yes
	No
)

// norm reads t: Yes and No are themselves, anything else is Unknown.
func (t Truth) norm() Truth {
	if t == Yes || t == No {
		return t
	}
	return Unknown
}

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
	// TargetsInScope says whether every target of the request is a member of the scope's target.
	// It is read only where Evaluate cannot judge membership itself: a SINGLE target is compared to
	// its reference and an explicit member set is checked locally.
	TargetsInScope Truth
	// LeaseDeadline is when the caller's answers stop being good enough to act on.
	LeaseDeadline time.Time
}

// Request is the effect about to commit.
type Request struct {
	// EffectKind is the kind of effect, for example config.set.
	EffectKind  string
	OriginClass control.Class
	Lines       int64
	// Targets are the identities the effect reaches: devices, or the one instance of a step.
	Targets []string
	// Devices is how many devices the effect reaches.
	Devices int64
	// Values maps each point written to its value, as a plain decimal or an enum member.
	Values map[string]string
	// OpenOperations counts the operations open under this envelope, this one included.
	OpenOperations int64
	// Usage is the STANDING envelope's use in the current period, this request included.
	Usage Usage
}

// Usage is a STANDING envelope's counters for the current period. Each counter includes the
// request being evaluated, so a counter below the request's own share is refused as unrecorded.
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
// A definite no refuses; a missing, unknown, stale or future-dated answer holds; an effect outside
// the terms refuses. Every definite no is looked for before any hold, so a missing answer never
// hides a refusal. An admission carries the earliest deadline any of its inputs allows, and the
// caller's in-transaction check is then only `now < Deadline`.
func Evaluate(env Envelope, req Request, ans Answers, now time.Time) Decision {
	t := env.Terms
	digest, err := Digest(t)
	if err != nil {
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
	if d, ok := checkBounds(t, req); !ok {
		return d
	}

	// First pass: every definite no.
	isAgent := t.Proposer.Class == ProposerAgent
	if isAgent && ans.FenceOpen.norm() == No {
		return refuse(CodeFenceClosed, "the kill fence is closed")
	}
	if needsMembershipAnswer(t) && ans.TargetsInScope.norm() == No {
		return refuse(CodeOutsideEnvelope, "a target is outside the approved scope")
	}
	if ans.Grantee.norm() == No {
		return refuse(CodeAuthorityRevoked, "the proposer no longer stands")
	}
	standing, unknown, selfUnknown := tally(env, digest, ans, now)
	possible := standing + unknown
	needsEligibleCount := selfUnknown && possible == t.Approvers.Required-1
	if possible < t.Approvers.Required && !needsEligibleCount {
		counted, _, selfCouldStand := tally(env, digest, Answers{Approvers: yesToAll(env), EligibleApprovers: ans.EligibleApprovers}, now)
		if counted >= t.Approvers.Required || (selfCouldStand && counted == t.Approvers.Required-1) {
			return refuse(CodeAuthorityRevoked, "an approver no longer stands")
		}
		return refuse(CodeNotApproved, "%d of %d required approvals stand", standing, t.Approvers.Required)
	}
	for _, c := range t.Conditions {
		// Only fresh evidence is a definite no: a stale or future-dated No holds below, like
		// any other answer that cannot be relied on.
		a, ok := ans.Conditions[c.Name]
		if ok && a.Holds.norm() == No && fresh(c, a, now) {
			return refuse(CodeConditionUnmet, "condition %s does not hold", c.Name)
		}
	}

	// Second pass: every missing or stale answer holds.
	if needsEligibleCount {
		return hold(CodeAuthorityUnavailable, "the eligible-approver count did not answer")
	}
	if t.Expiry.NotBefore != nil && now.Before(*t.Expiry.NotBefore) {
		return hold(CodeNotYetValid, "the approval starts at %s", t.Expiry.NotBefore.UTC().Format(time.RFC3339))
	}
	if isAgent && ans.FenceOpen.norm() != Yes {
		return hold(CodeAuthorityUnavailable, "the kill fence did not answer")
	}
	if needsMembershipAnswer(t) && ans.TargetsInScope.norm() != Yes {
		return hold(CodeAuthorityUnavailable, "target membership did not answer")
	}
	if ans.Grantee.norm() != Yes {
		return hold(CodeAuthorityUnavailable, "the proposer's standing did not answer")
	}
	if standing < t.Approvers.Required {
		return hold(CodeAuthorityUnavailable, "an approver's standing did not answer")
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
		if !ok || a.Holds.norm() != Yes || a.ObservedAt.IsZero() {
			return hold(CodeConditionStale, "condition %s did not answer", c.Name)
		}
		if a.ObservedAt.After(now) {
			return hold(CodeConditionStale, "condition %s's evidence is dated in the future", c.Name)
		}
		stale := a.ObservedAt.Add(time.Duration(c.MaxAgeSeconds) * time.Second)
		if !now.Before(stale) {
			return hold(CodeConditionStale, "condition %s's evidence is too old", c.Name)
		}
		if stale.Before(deadline) {
			deadline = stale
		}
	}
	if t.Kind == KindExecutorStep {
		// One approval per step, standing for a bounded time after it was given.
		for _, a := range env.Approvals {
			if a.TermsDigest != digest || !locallyValid(t, a, now) {
				continue
			}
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

// fresh reports whether a's evidence for c is dated, not in the future, and younger than c's
// maximum age at now.
func fresh(c Condition, a ConditionAnswer, now time.Time) bool {
	return !a.ObservedAt.IsZero() && !a.ObservedAt.After(now) &&
		now.Before(a.ObservedAt.Add(time.Duration(c.MaxAgeSeconds)*time.Second))
}

// needsMembershipAnswer reports whether target membership needs the caller's answer: a target
// that is neither SINGLE nor an explicit member set.
func needsMembershipAnswer(t Terms) bool {
	return t.Scope.Target.Kind != TargetSingle && len(t.Scope.Target.Members) == 0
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
	case len(req.Targets) == 0 || !isSet(req.Targets):
		return out("the request must name a set of targets")
	}
	switch {
	case t.Scope.Target.Kind == TargetSingle:
		if len(req.Targets) != 1 || req.Targets[0] != t.Scope.Target.Ref {
			return out("the request's target is not the approved one")
		}
	case len(t.Scope.Target.Members) > 0:
		for _, target := range req.Targets {
			if !contains(t.Scope.Target.Members, target) {
				return out("target %q is outside the approved members", target)
			}
		}
	}
	if int64(len(req.Targets)) > t.Scope.Count {
		return out("%d targets exceed the scope's %d", len(req.Targets), t.Scope.Count)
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
		minActuations := int64(0)
		if req.Devices > 0 {
			minActuations = 1
		}
		for _, c := range []struct {
			used, least int64
			limit       *int64
			what        string
		}{
			{req.Usage.LinesThisPeriod, req.Lines, r.MaxLinesPerPeriod, "lines this period"},
			{req.Usage.OperationsThisPeriod, 1, r.MaxOperationsPerPeriod, "operations this period"},
			{req.Usage.MaxActuationsOnDevice, minActuations, r.MaxActuationsPerDevicePerDay, "actuations on one device today"},
		} {
			if c.used < c.least {
				return out("the %s counter does not include this request", c.what)
			}
			if c.limit != nil && c.used > *c.limit {
				return out("%d %s exceed the rate", c.used, c.what)
			}
		}
	}
	return Decision{}, true
}

func (vb ValueBound) admits(value string) bool {
	if len(vb.Enum) > 0 {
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

func yesToAll(env Envelope) map[ApproverKey]Truth {
	out := map[ApproverKey]Truth{}
	for _, a := range env.Approvals {
		out[ApproverKey{a.Principal, a.Sid}] = Yes
	}
	return out
}

// tally counts, per distinct principal, the best answer among that principal's locally valid
// approvals of these exact terms (digest): standing is how many principals have a sign-in
// user-management answers Yes for, unknown how many more have one still unanswered. The proposer
// counts only through the self-approval rule; selfUnknown reports a self-approval that would count
// but for an unanswered eligible-approver count. The order of the approvals never matters.
func tally(env Envelope, digest string, ans Answers, now time.Time) (standing, unknown int, selfUnknown bool) {
	best := map[string]Truth{}
	for _, a := range env.Approvals {
		answer, counts, self := countable(env.Terms, digest, a, ans, now)
		selfUnknown = selfUnknown || self
		if !counts {
			continue
		}
		switch prev, seen := best[a.Principal]; {
		case !seen, answer == Yes, answer == Unknown && prev == No:
			best[a.Principal] = answer
		}
	}
	for _, answer := range best {
		switch answer {
		case Yes:
			standing++
		case Unknown:
			unknown++
		}
	}
	return standing, unknown, selfUnknown
}

// countable reports whether approval a can count toward t (digest is t's digest) and, when it
// can, the answer for its sign-in. selfUnknown reports the proposer's own approval held back only
// by an unanswered eligible-approver count.
func countable(t Terms, digest string, a Approval, ans Answers, now time.Time) (answer Truth, counts, selfUnknown bool) {
	if a.TermsDigest != digest || !locallyValid(t, a, now) {
		return Unknown, false, false
	}
	answer = ans.Approvers[ApproverKey{a.Principal, a.Sid}].norm()
	if a.Principal == t.Proposer.Principal {
		switch selfAdmitted(t, a, ans) {
		case No:
			return Unknown, false, false
		case Unknown:
			return Unknown, false, answer != No
		}
	} else if a.SelfApproved {
		return Unknown, false, false // only the proposer approves their own request
	}
	return answer, true, false
}

// Counted returns, in their order, the approvals in env that stand under ans at now: locally
// valid approvals of these exact terms, let through by the self-approval rule where the proposer
// gave them, whose sign-in is answered Yes. It is what an admission rests on, so a caller that
// records or consumes approvals when it admits records and consumes these. Terms that do not
// digest count nothing.
func Counted(env Envelope, ans Answers, now time.Time) []Approval {
	digest, err := Digest(env.Terms)
	if err != nil {
		return nil
	}
	var out []Approval
	for _, a := range env.Approvals {
		if answer, counts, _ := countable(env.Terms, digest, a, ans, now); counts && answer == Yes {
			out = append(out, a)
		}
	}
	return out
}

func locallyValid(t Terms, a Approval, now time.Time) bool {
	if a.Sid == "" || a.Class != ProposerPerson || a.StepUpAt == nil || !canonicalPrincipal(a.Principal) {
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
// already refused the rule for a non-person proposer, two required approvers (so DESTRUCTIVE
// impact) and a SAFETY or EMERGENCY class.
func selfAdmitted(t Terms, a Approval, ans Answers) Truth {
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
