// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"slices"
	"testing"
)

// control:hold is a tenant's own instrument: grantable by a tenant role, never by a
// system role, and present in the vocabulary a role write validates against.
func TestControlHoldVocabularyAndTier(t *testing.T) {
	if string(ControlHold) != "control:hold" || !ValidAuthority("control:hold") {
		t.Fatal("control:hold must be a grantable authority")
	}
	tiers, ok := TiersOf(ControlHold)
	if !ok || len(tiers) != 1 || tiers[0] != TierTenant {
		t.Fatalf("control:hold must be tenant-only, got %v (known=%v)", tiers, ok)
	}
	if !slices.Contains(Authorities(), "control:hold") {
		t.Fatal("the complete vocabulary must offer control:hold")
	}
	if !slices.Contains(AuthoritiesForScope(TierTenant), "control:hold") {
		t.Fatal("tenant roles must be able to grant control:hold")
	}
	if slices.Contains(AuthoritiesForScope(TierSystem), "control:hold") {
		t.Fatal("system roles must not offer a tenant-only authority")
	}
	// The emergency class ships with enforcement, not before it: an authority nothing
	// reads would be a grant that looks like power and is none.
	if ValidAuthority("control:emergency") {
		t.Fatal("control:emergency must not be grantable in this release")
	}
}

// A hold is a person's instrument. No OAuth scope, agent proposal or service token may
// come to carry it without a decision of its own.
func TestControlHoldIsNotDelegated(t *testing.T) {
	for scope, ceiling := range scopeAllowances {
		if slices.Contains(ceiling, string(ControlHold)) {
			t.Errorf("scope %s contains control:hold", scope)
		}
	}
	for scope, ceiling := range actScopeCeilings {
		if slices.Contains(ceiling, string(ControlHold)) {
			t.Errorf("action scope %s contains control:hold", scope)
		}
	}
	for proposal, source := range proposalSources {
		if source == ControlHold || proposal == ControlHold {
			t.Errorf("control:hold appears in proposalSources: %s -> %s", proposal, source)
		}
	}
	for caller, authorities := range serviceCallers {
		if slices.Contains(authorities, ControlHold) {
			t.Errorf("service %s carries control:hold: %v", caller, authorities)
		}
	}
}

// Editing or reading a device must not imply the power to hold it; the tenant
// administrator's wildcard does.
func TestControlHoldRequiresAnExplicitGrantOrWildcard(t *testing.T) {
	for _, authority := range []Authority{ControlHold, AuthorityAll} {
		if err := Authorize(ctxWith(tenantAccessClaims(string(authority))), ControlHold); err != nil {
			t.Errorf("tenant grant %s did not satisfy control:hold: %v", authority, err)
		}
	}
	for _, authority := range []Authority{DeviceRead, DeviceWrite, FleetOperate} {
		if err := Authorize(ctxWith(tenantAccessClaims(string(authority))), ControlHold); err == nil {
			t.Fatalf("%s must not imply control:hold", authority)
		}
	}
}
