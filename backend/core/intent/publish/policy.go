// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package publish

import (
	"github.com/devicechain-io/dc-microservice/intent"
)

// judgeDigest turns a digest answer about the intent's own target into a decision: nil when the
// target may be published, or the refusal. The order is fixed, and is the code precedence:
//
//  1. a rejected answer: TARGET_REJECTED with the seam's code. A rejection with no code, or with
//     a code this build does not know, is not a decided answer and is DEPENDENCY_UNAVAILABLE.
//     TARGET_TOO_LARGE is one of these codes, and it wins over CEILING_EXCEEDED (ruling D5-b);
//  2. an answer that is inconsistent with itself or with the question is DEPENDENCY_UNAVAILABLE:
//     the wrong resolved version, a negative or impossible count, a missing digest, or
//     declarations that are malformed or do not sum to the member count;
//  3. more members than ceiling.maxDevices is CEILING_EXCEEDED;
//  4. the declaration policy (declarationPolicy).
func judgeDigest(s intent.Spec, a DigestAnswer, r Rulings) error {
	if a.Rejected {
		if a.Code == nil || !KnownTargetCode(*a.Code) {
			return refuse(CodeDependencyUnavailable, "device-management rejected the target with no code this build knows")
		}
		if *a.Code == TargetTooLarge && !r.TargetTooLargeIsRejected {
			// The other side of ruling D5-b: a target over the platform limit is necessarily over
			// the spec's ceiling, which is at most intent.MaxDevicesPerIntent. The seam does not
			// count past its limit, so no member count is reported.
			e := refuse(CodeCeilingExceeded, "group %s version %d has more than %d members, over the ceiling of %d",
				s.Target.GroupToken, s.Target.GroupVersion, intent.MaxDevicesPerIntent, s.Ceiling.MaxDevices)
			e.MaxDevices = s.Ceiling.MaxDevices
			return e
		}
		e := refuse(CodeTargetRejected, "device-management refused group %s version %d: %s",
			s.Target.GroupToken, s.Target.GroupVersion, *a.Code)
		e.TargetCode = *a.Code
		return e
	}
	if err := checkDigestAnswer(s, a); err != nil {
		return err
	}
	if a.MemberCount > s.Ceiling.MaxDevices {
		e := refuse(CodeCeilingExceeded, "group %s version %d has %d members, over the ceiling of %d",
			s.Target.GroupToken, s.Target.GroupVersion, a.MemberCount, s.Ceiling.MaxDevices)
		n := a.MemberCount
		e.MemberCount, e.MaxDevices = &n, s.Ceiling.MaxDevices
		return e
	}
	return declarationPolicy(s, a.MemberCount, a.Declarations)
}

// checkDigestAnswer refuses an accepted answer that cannot have come from a correct observation
// of this target. A wrong answer is never published over.
func checkDigestAnswer(s intent.Spec, a DigestAnswer) error {
	bad := func(why string) error {
		return refuse(CodeDependencyUnavailable, "device-management's digest answer is inconsistent: %s", why)
	}
	switch {
	case a.ResolvedVersion != s.Target.GroupVersion:
		return bad("it observed another group version")
	case a.MemberCount < 0 || a.PresentCount < 0 || a.OversizeCount < 0:
		return bad("a count is negative")
	case a.PresentCount > a.MemberCount || a.OversizeCount > a.PresentCount:
		return bad("more members hold a value than exist")
	case a.MemberCount > intent.MaxDevicesPerIntent:
		return bad("it counted more members than the seam may observe")
	case a.Digest == nil:
		return bad("an accepted answer carries no digest")
	case a.Code != nil || a.Reason != nil:
		return bad("an accepted answer carries a rejection reason")
	}
	seen := map[string]bool{}
	var sum int64
	for _, d := range a.Declarations {
		key := "<undeclared>"
		if d.DeclaredValueType != nil {
			if !intent.ValidValueType(*d.DeclaredValueType) {
				return bad("a declaration names an unknown value type")
			}
			key = *d.DeclaredValueType
		}
		if seen[key] {
			return bad("a value type is counted twice")
		}
		seen[key] = true
		if d.Count < 1 {
			return bad("a declaration counts no members")
		}
		sum += d.Count
		if sum > a.MemberCount {
			break
		}
	}
	if sum != a.MemberCount {
		return bad("the declarations do not sum to the member count")
	}
	return nil
}

// declarationPolicy decides publication from the declaration counts alone, through intent.Fits,
// the function Diff classifies with:
//
//   - an empty target publishes (EMPTY_TARGET is a status, not a refusal);
//   - if any member fits, it publishes: the members that do not fit are counted by evaluation;
//   - if none fits, DECLARED_TYPE_MISMATCH when any member declares the key, and KEY_UNDECLARED
//     when none does.
//
// An unset intent fits every member that declares the key.
func declarationPolicy(s intent.Spec, memberCount int64, decls []Declaration) error {
	if memberCount == 0 {
		return nil
	}
	declared := false
	for _, d := range decls {
		ok, err := intent.Fits(s, d.DeclaredValueType)
		if err != nil {
			return refuse(CodeInvalidSpec, "%v", err)
		}
		if ok {
			return nil
		}
		if d.DeclaredValueType != nil {
			declared = true
		}
	}
	if declared {
		return refuse(CodeDeclaredTypeMismatch,
			"no member of group %s version %d declares %s with type %s", s.Target.GroupToken, s.Target.GroupVersion,
			s.Point.ConfigKey, s.Value.ValueType)
	}
	return refuse(CodeKeyUndeclared, "no member of group %s version %d declares %s",
		s.Target.GroupToken, s.Target.GroupVersion, s.Point.ConfigKey)
}
