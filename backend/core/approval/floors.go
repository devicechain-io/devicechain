// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package approval

import (
	"errors"
	"fmt"
	"math/big"
	"reflect"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/devicechain-io/dc-microservice/control"
)

// Platform floors. A policy may tighten any of them and never loosen one.
const (
	// RolloutTwoPersonOver is the device count above which a STANDING envelope needs two people.
	// It is user-management's agent-policy rollout floor, reused.
	RolloutTwoPersonOver = 100
	// MaxStepUpAge is the oldest second factor any approval may rest on.
	MaxStepUpAge = time.Hour
	// ExecutorStepStepUpMaxAge is the oldest second factor an executor-step approval may rest on.
	ExecutorStepStepUpMaxAge = 5 * time.Minute
	// ExecutorStepApprovalLife is how long one executor-step approval stands after it is given.
	ExecutorStepApprovalLife = 30 * time.Minute
	// MaxStandingLifetime is the longest a STANDING envelope may last from its request.
	MaxStandingLifetime = 90 * 24 * time.Hour
	// CoolingOff is how long a sole administrator waits, after their own request, before they may
	// approve it themselves.
	CoolingOff = time.Hour
	// MaxRequired is the most approvers any envelope requires.
	MaxRequired = 2
	// MaxEvidenceAge is the oldest evidence any condition may accept.
	MaxEvidenceAge = 24 * time.Hour
	// MaxRatePeriod is the longest rate period.
	MaxRatePeriod = 366 * 24 * time.Hour
)

// Code is a platform-authored reason. Codes are stable spellings, never free text.
type Code string

const (
	CodeInvalidEnvelope        Code = "INVALID_ENVELOPE"
	CodeBelowFloor             Code = "BELOW_FLOOR"
	CodeEmergencyNotApprovable Code = "EMERGENCY_NOT_APPROVABLE"
	CodeNotApproved            Code = "NOT_APPROVED"
	CodeAlreadyConsumed        Code = "ALREADY_CONSUMED"
	CodeEnvelopeExpired        Code = "ENVELOPE_EXPIRED"
	CodeEnvelopeRevoked        Code = "ENVELOPE_REVOKED"
	CodeNotYetValid            Code = "NOT_YET_VALID"
	CodeAuthorityRevoked       Code = "AUTHORITY_REVOKED"
	CodeAuthorityUnavailable   Code = "AUTHORITY_UNAVAILABLE"
	CodeConditionStale         Code = "CONDITION_STALE"
	CodeConditionUnmet         Code = "CONDITION_UNMET"
	CodeOutsideEnvelope        Code = "OUTSIDE_ENVELOPE"
	CodeFenceClosed            Code = "FENCE_CLOSED"
)

// Error is a refusal of terms, with its code.
type Error struct {
	Code   Code
	Detail string
}

func (e *Error) Error() string { return string(e.Code) + ": " + e.Detail }

func invalid(format string, args ...any) error {
	return &Error{Code: CodeInvalidEnvelope, Detail: fmt.Sprintf(format, args...)}
}

func belowFloor(format string, args ...any) error {
	return &Error{Code: CodeBelowFloor, Detail: fmt.Sprintf(format, args...)}
}

// CodeOf returns err's code, or "" when err is not an *Error.
func CodeOf(err error) Code {
	var e *Error
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

// RequiredFloor is the fewest approvers the platform allows for t.
func RequiredFloor(t Terms) int {
	if t.Impact == ImpactDestructive {
		return 2
	}
	if c, _ := t.Kind.Consumption(); c == Standing &&
		(t.Scope.MaxDevices > RolloutTwoPersonOver || t.Scope.Count > RolloutTwoPersonOver) {
		return 2
	}
	return 1
}

// StepUpCeiling is the oldest second factor the platform allows for t's kind.
func StepUpCeiling(k Kind) time.Duration {
	if k == KindExecutorStep {
		return ExecutorStepStepUpMaxAge
	}
	return MaxStepUpAge
}

// originCeiling is the highest origin class a proposer class may ever be granted. EMERGENCY is
// never granted (Validate refuses it outright).
func originCeiling(p ProposerClass) control.Class {
	switch p {
	case ProposerAgent, ProposerReconciler:
		return control.ClassOptimization
	case ProposerPackage:
		return control.ClassSchedule
	case ProposerPerson:
		return control.ClassSafety
	default:
		return control.ClassManual
	}
}

// Validate refuses terms that are malformed or below a platform floor. It is the whole of what
// "a policy may tighten and never loosen" means: whatever a policy set, terms below a floor are
// refused here, so they can never be approved or evaluated.
func Validate(t Terms) error {
	consumption, ok := t.Kind.Consumption()
	if !ok {
		return invalid("unknown kind %q", t.Kind)
	}
	if bad := invalidUTF8(reflect.ValueOf(t)); bad != "" {
		return invalid("%s is not valid UTF-8", bad)
	}
	switch {
	case t.Token == "", t.Tenant == "", t.Area == "":
		return invalid("token, tenant and area are required")
	case t.Version < 1:
		return invalid("version must be at least 1")
	case t.Subject.Ref == "" || t.Subject.Digest == "":
		return invalid("the subject needs a reference and a digest")
	case !canonicalPrincipal(t.Proposer.Principal) || !t.Proposer.Class.valid():
		return invalid("the proposer needs a canonically spelled principal and a known class")
	case t.Impact.rank() == 0:
		return invalid("unknown impact %q", t.Impact)
	case !t.OriginClassMax.Valid():
		return invalid("unknown origin class %q", t.OriginClassMax)
	}
	if t.OriginClassMax == control.ClassEmergency {
		return &Error{Code: CodeEmergencyNotApprovable, Detail: "EMERGENCY acts under a named authority, never under an approval"}
	}
	if t.OriginClassMax.Rank() > originCeiling(t.Proposer.Class).Rank() {
		return belowFloor("a %s proposer may not be granted %s", t.Proposer.Class, t.OriginClassMax)
	}
	if err := validateScope(t.Scope); err != nil {
		return err
	}
	if err := validateBounds(t.Bounds, t.Scope.Points); err != nil {
		return err
	}
	switch {
	case consumption == Standing && t.Rate == nil:
		return invalid("a STANDING envelope needs a rate")
	case consumption == OneTime && t.Rate != nil:
		return invalid("a ONE_TIME envelope carries no rate")
	case t.Rate != nil && (t.Rate.PeriodSeconds < 1 || t.Rate.PeriodSeconds > seconds(MaxRatePeriod)):
		return invalid("the rate period must be positive and at most %s", MaxRatePeriod)
	}
	if t.Rate != nil {
		for _, l := range []*int64{t.Rate.MaxLinesPerPeriod, t.Rate.MaxOperationsPerPeriod, t.Rate.MaxActuationsPerDevicePerDay} {
			if l != nil && *l < 0 {
				return invalid("a rate limit may not be negative")
			}
		}
	}
	if err := validateExpiry(t.Expiry, consumption); err != nil {
		return err
	}
	if err := validateApprovers(t); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, c := range t.Conditions {
		if c.Name == "" || c.MaxAgeSeconds < 1 || c.MaxAgeSeconds > seconds(MaxEvidenceAge) || seen[c.Name] {
			return invalid("each condition needs a unique name and an evidence age of at most %s", MaxEvidenceAge)
		}
		seen[c.Name] = true
	}
	if !isSet(t.Evidence.Required) {
		return invalid("required evidence must be a set of non-empty names")
	}
	return nil
}

func validateScope(s Scope) error {
	switch {
	case !s.Target.Kind.valid():
		return invalid("unknown target kind %q", s.Target.Kind)
	case s.Target.Kind == TargetSingle && len(s.Target.Members) > 0:
		return invalid("a SINGLE target may not have members")
	case s.Target.Kind == TargetSingle && (s.Target.Ref == "" || s.Count != 1):
		return invalid("a SINGLE target needs a reference and a count of one")
	case s.Target.Ref == "" && s.Target.MemberDigest == "":
		return invalid("the target needs a reference or a member digest")
	case s.Count < 1:
		return invalid("the scope must name at least one target")
	case s.MaxDevices < 0:
		return invalid("the device ceiling may not be negative")
	case !isSet(s.Points):
		return invalid("points must be a set of non-empty names")
	case len(s.Target.Members) > 0 && !isSet(s.Target.Members):
		return invalid("members must be a set of non-empty names")
	case len(s.Target.Members) > 0 && int64(len(s.Target.Members)) != s.Count:
		return invalid("the scope count must equal its member count")
	}
	return nil
}

func validateBounds(b Bounds, points []string) error {
	if len(b.Kinds) == 0 || !isSet(b.Kinds) {
		return invalid("bounds need a set of effect kinds")
	}
	if b.MaxLinesPerOperation < 1 || b.MaxOperationsOpen < 1 {
		return invalid("line and open-operation ceilings must be positive")
	}
	if b.Safety.SettleDeadlineSeconds < 1 {
		return invalid("the settle deadline must be positive")
	}
	for _, l := range []*int64{b.Safety.MaxPostsPerSecond, b.Safety.FailureThreshold, b.Safety.AmbiguityThreshold} {
		if l != nil && *l < 0 {
			return invalid("a safety limit may not be negative")
		}
	}
	for point, vb := range b.Values {
		if !contains(points, point) {
			return invalid("a value bound names %q, which is not a scope point", point)
		}
		hasRange := vb.Min != nil || vb.Max != nil
		if hasRange == (len(vb.Enum) > 0) {
			return invalid("the bound on %q must be exactly one of a range or a non-empty enum", point)
		}
		if !isSet(vb.Enum) {
			return invalid("the enum on %q must be a set", point)
		}
		lo, hi, err := vb.rangeRats()
		if err != nil {
			return invalid("the range on %q: %v", point, err)
		}
		if lo != nil && hi != nil && lo.Cmp(hi) > 0 {
			return invalid("the range on %q is empty", point)
		}
	}
	return nil
}

func validateExpiry(e Expiry, c Consumption) error {
	switch {
	case e.RequestedAt.IsZero():
		return invalid("the request time is required")
	case !e.ApproveBy.After(e.RequestedAt):
		return invalid("approve-by must follow the request")
	case !e.ExpiresAt.After(e.RequestedAt):
		return invalid("the expiry must follow the request")
	case e.NotBefore != nil && !e.NotBefore.Before(e.ExpiresAt):
		return invalid("not-before must precede the expiry")
	}
	if c == Standing && e.ExpiresAt.Sub(e.RequestedAt) > MaxStandingLifetime {
		return belowFloor("a STANDING envelope may last at most %s", MaxStandingLifetime)
	}
	return nil
}

func validateApprovers(t Terms) error {
	a := t.Approvers
	switch {
	case a.Required < 1 || a.Required > MaxRequired:
		return invalid("required approvers must be 1 or 2")
	case a.Required < RequiredFloor(t):
		return belowFloor("these terms need %d approvers", RequiredFloor(t))
	case len(a.Authorities) == 0 || !isSet(a.Authorities):
		return invalid("approvers need a set of authorities")
	case a.StepUpMaxAgeSeconds < 1:
		return invalid("the step-up age must be positive")
	case a.StepUpMaxAgeSeconds > seconds(StepUpCeiling(t.Kind)):
		return belowFloor("a %s approval may rest on a second factor at most %s old", t.Kind, StepUpCeiling(t.Kind))
	}
	switch a.SelfRule {
	case SelfNever:
	case SelfSoleAdminCoolingOff:
		switch {
		case t.Proposer.Class != ProposerPerson:
			return belowFloor("only a person may approve their own request")
		case a.Required != 1:
			// This also refuses DESTRUCTIVE impact, whose floor is two approvers.
			return belowFloor("self-approval never stands in for a second approver")
		case t.OriginClassMax.Rank() >= control.ClassSafety.Rank():
			return belowFloor("SAFETY and EMERGENCY changes are never self-approved")
		}
	default:
		return invalid("unknown self rule %q", a.SelfRule)
	}
	return nil
}

func (vb ValueBound) rangeRats() (lo, hi *big.Rat, err error) {
	if vb.Min != nil {
		if lo, err = parseDecimal(*vb.Min); err != nil {
			return nil, nil, err
		}
	}
	if vb.Max != nil {
		if hi, err = parseDecimal(*vb.Max); err != nil {
			return nil, nil, err
		}
	}
	return lo, hi, nil
}

// decimalPattern is plain decimal notation: an optional sign, an integer part without leading
// zeros, an optional fraction. No exponent, no base prefix, no fraction bar.
var decimalPattern = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?$`)

// parseDecimal reads an exact decimal in plain notation.
func parseDecimal(s string) (*big.Rat, error) {
	if !decimalPattern.MatchString(s) {
		return nil, fmt.Errorf("%q is not a plain decimal", s)
	}
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		return nil, fmt.Errorf("%q is not a plain decimal", s)
	}
	return r, nil
}

// seconds is d in whole seconds, for comparing a stored seconds count with a limit without
// multiplying the stored count, which could overflow.
func seconds(d time.Duration) int64 { return int64(d / time.Second) }

// canonicalPrincipal reports whether p could be user-management's canonical spelling of a sign-in
// name: non-empty, trimmed, no upper-case letter, and an ASCII domain (user-management stores the
// IDNA form). It cannot prove p canonical; it refuses the spellings it can tell are not.
func canonicalPrincipal(p string) bool {
	if p == "" || p != strings.TrimSpace(p) || p != strings.ToLower(p) || !utf8.ValidString(p) {
		return false
	}
	if at := strings.LastIndex(p, "@"); at >= 0 {
		for _, r := range p[at+1:] {
			if r > unicode.MaxASCII {
				return false
			}
		}
	}
	return true
}

// invalidUTF8 names the first string in v that is not valid UTF-8, or returns "". The canonical
// JSON replaces invalid bytes, so two different strings would otherwise share a digest.
func invalidUTF8(v reflect.Value) string {
	switch v.Kind() {
	case reflect.String:
		if !utf8.ValidString(v.String()) {
			return fmt.Sprintf("%q", v.String())
		}
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			return invalidUTF8(v.Elem())
		}
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			if v.Type().Field(i).IsExported() {
				if bad := invalidUTF8(v.Field(i)); bad != "" {
					return bad
				}
			}
		}
	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			if bad := invalidUTF8(v.Index(i)); bad != "" {
				return bad
			}
		}
	case reflect.Map:
		iter := v.MapRange()
		for iter.Next() {
			if bad := invalidUTF8(iter.Key()); bad != "" {
				return bad
			}
			if bad := invalidUTF8(iter.Value()); bad != "" {
				return bad
			}
		}
	}
	return ""
}

func isSet(xs []string) bool {
	seen := map[string]bool{}
	for _, x := range xs {
		if x == "" || seen[x] {
			return false
		}
		seen[x] = true
	}
	return true
}

func contains(xs []string, x string) bool {
	for _, y := range xs {
		if y == x {
			return true
		}
	}
	return false
}
