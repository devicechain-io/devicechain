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
	for _, tc := range []struct {
		name string
		life time.Duration
	}{
		{"shorter", 10 * time.Minute},
		{"zero life", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requested := approved
			requested.Expiry.ExpiresAt = requested.Expiry.ApproveBy.Add(tc.life)
			if err := Validate(requested); err != nil {
				t.Fatalf("requested terms must be valid: %v", err)
			}
			if got := Compare(approved, requested); got != ledger.PolicyIncomparable || Reusable(got) {
				t.Errorf("Compare = %s, want incomparable and unusable", got)
			}
		})
	}
}

// A sole administrator's typed confirmation names the count and kinds, so changing either while
// self-approval is allowed needs a fresh approval.
func TestCompareChangedConfirmationUnderSelfApproval(t *testing.T) {
	approved := intentTerms()
	approved.Approvers.SelfRule = SelfSoleAdminCoolingOff
	approved.Expiry.ApproveBy = approved.Expiry.RequestedAt.Add(CoolingOff + time.Minute)
	approved.Bounds.Kinds = []string{"config.set", "facets.set"}
	if err := Validate(approved); err != nil {
		t.Fatalf("approved terms must be valid: %v", err)
	}
	for _, tc := range []struct {
		name   string
		narrow func(*Terms)
	}{
		{"count", func(requested *Terms) {
			requested.Scope.Count = 40
			requested.Scope.MaxDevices = 40
			requested.Bounds.MaxLinesPerOperation = 40
		}},
		{"effect kinds", func(requested *Terms) {
			requested.Bounds.Kinds = []string{"config.set"}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			approved := approved
			requested := approved
			tc.narrow(&requested)
			if err := Validate(requested); err != nil {
				t.Fatalf("requested terms must be valid: %v", err)
			}
			if got := Compare(approved, requested); got != ledger.PolicyIncomparable || Reusable(got) {
				t.Errorf("Compare = %s, want incomparable and unusable", got)
			}
			approved.Approvers.SelfRule, requested.Approvers.SelfRule = SelfNever, SelfNever
			if got := Compare(approved, requested); got != ledger.PolicyNarrower || !Reusable(got) {
				t.Errorf("Compare without self-approval = %s, want narrower and reusable", got)
			}
		})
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

// A digest supplied on one side only adds metadata: identical explicit members stay the same target.
func TestCompareMemberDigestSuppliedOnOneSide(t *testing.T) {
	approved := intentTerms()
	approved.Scope.Target.Members = devices(int(approved.Scope.Count))
	approved.Scope.Target.MemberDigest = ""
	requested := approved
	requested.Scope.Target.MemberDigest = "sha256:ee"
	for name, pair := range map[string][2]Terms{"added": {approved, requested}, "dropped": {requested, approved}} {
		if got := Compare(pair[0], pair[1]); got != ledger.PolicySame {
			t.Errorf("%s: Compare = %s, want same", name, got)
		}
	}
}

// When the approval deadline falls inside the cooling-off, no self-approval can count, so a
// changed confirmation does not block reuse.
func TestCompareChangedConfirmationInsideCoolingOff(t *testing.T) {
	approved := intentTerms()
	approved.Approvers.SelfRule = SelfSoleAdminCoolingOff
	approved.Expiry.ApproveBy = approved.Expiry.RequestedAt.Add(30 * time.Minute)
	requested := approved
	requested.Scope.Count, requested.Scope.MaxDevices, requested.Bounds.MaxLinesPerOperation = 40, 40, 40
	if err := Validate(requested); err != nil {
		t.Fatalf("requested terms must be valid: %v", err)
	}
	if got := Compare(approved, requested); got != ledger.PolicyNarrower {
		t.Errorf("Compare = %s, want narrower", got)
	}
}

// Core caps one approval's life, so spans beyond the cap compare as the same life.
func TestCompareStepApprovalLifeAboveTheCap(t *testing.T) {
	approved := stepTerms()
	approved.Expiry.ExpiresAt = approved.Expiry.ApproveBy.Add(60 * time.Minute)
	requested := approved
	requested.Expiry.ExpiresAt = requested.Expiry.ApproveBy.Add(45 * time.Minute)
	if got := Compare(approved, requested); got != ledger.PolicyNarrower {
		t.Errorf("Compare = %s, want narrower", got)
	}
}
