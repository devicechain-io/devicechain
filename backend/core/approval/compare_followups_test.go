// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package approval

import (
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/ledger"
)

// The same members under two digests are not the same target: the terms disagree about the set.
func TestCompareSameMembersDifferentDigest(t *testing.T) {
	approved := intentTerms()
	approved.Scope.Target.Members = devices(int(approved.Scope.Count))
	requested := approved
	requested.Scope.Target.MemberDigest = "sha256:ee"
	if got := Compare(approved, requested); got != ledger.PolicyIncomparable || Reusable(got) {
		t.Errorf("Compare = %s, want incomparable and unusable", got)
	}
}

// A shorter approval life on an executor step is a tighter prerequisite, not a narrower window.
func TestCompareShorterStepApprovalLife(t *testing.T) {
	approved := stepTerms()
	approved.Expiry.ExpiresAt = approved.Expiry.ApproveBy.Add(30 * time.Minute)
	requested := approved
	requested.Expiry.ExpiresAt = requested.Expiry.ApproveBy.Add(10 * time.Minute)
	if err := Validate(requested); err != nil {
		t.Fatalf("requested terms must be valid: %v", err)
	}
	if got := Compare(approved, requested); got != ledger.PolicyIncomparable || Reusable(got) {
		t.Errorf("Compare = %s, want incomparable and unusable", got)
	}
}

// A sole administrator's typed confirmation names the count and kinds, so changing either while
// self-approval is allowed needs a fresh approval.
func TestCompareChangedConfirmationUnderSelfApproval(t *testing.T) {
	approved := intentTerms()
	approved.Approvers.SelfRule = SelfSoleAdminCoolingOff
	requested := approved
	requested.Scope.Count = 40
	requested.Scope.MaxDevices = 40
	requested.Bounds.MaxLinesPerOperation = 40
	if err := Validate(requested); err != nil {
		t.Fatalf("requested terms must be valid: %v", err)
	}
	if got := Compare(approved, requested); got != ledger.PolicyIncomparable || Reusable(got) {
		t.Errorf("Compare = %s, want incomparable and unusable", got)
	}
	// With self-approval off the confirmation is not in play and narrowing still reuses.
	approved.Approvers.SelfRule, requested.Approvers.SelfRule = SelfNever, SelfNever
	if got := Compare(approved, requested); got != ledger.PolicyNarrower {
		t.Errorf("Compare without self-approval = %s, want narrower", got)
	}
}

func TestValidateSingleTargetShape(t *testing.T) {
	for name, edit := range map[string]func(*Terms){
		"no reference": func(x *Terms) { x.Scope.Target.Ref, x.Scope.Target.MemberDigest = "", "sha256:dd" },
		"count of two": func(x *Terms) { x.Scope.Count = 2 },
	} {
		x := stepTerms()
		edit(&x)
		if err := Validate(x); err == nil {
			t.Errorf("%s: malformed SINGLE target accepted", name)
		}
	}
}
