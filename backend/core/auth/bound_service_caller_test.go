// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"slices"
	"testing"
)

// The bound service list is closed and holds exactly the fleet manager. Adding a caller is a
// decision of its own, made with the deployment that mounts its credential.
func TestBoundServiceCallersAreExactlyTheFleetManager(t *testing.T) {
	if got := BoundServiceCallerNames(); !slices.Equal(got, []string{FleetManagerCaller}) {
		t.Fatalf("BoundServiceCallerNames() = %v, want [%s]", got, FleetManagerCaller)
	}
	if !IsBoundServiceCaller(FleetManagerCaller) || !IsBoundCaller(FleetManagerCaller) {
		t.Fatal("the fleet manager is not a bound service caller")
	}
	for _, a := range []string{"", "automation", "Fleet-Manager", "fleet-manager ", "fleet_manager", "user-management"} {
		if IsBoundServiceCaller(a) {
			t.Errorf("IsBoundServiceCaller(%q) = true", a)
		}
	}
}

// A bound service caller is never an area: being area-bound brings a reduced instance document, a
// login, a Secret and chart mounts in the data plane, none of which such a caller may get.
func TestBoundServiceCallersAreNotAreas(t *testing.T) {
	for _, name := range BoundServiceCallerNames() {
		if IsAreaBoundCaller(name) {
			t.Errorf("%s is both a bound service caller and area-bound", name)
		}
	}
	if slices.Contains(AreaBoundCallerNames(), FleetManagerCaller) {
		t.Fatal("the fleet manager joined the area-bound list")
	}
}

// The bound mint serves the union, and nothing else.
func TestBoundCallersAreTheUnion(t *testing.T) {
	want := append(AreaBoundCallerNames(), BoundServiceCallerNames()...)
	slices.Sort(want)
	if got := BoundCallerNames(); !slices.Equal(got, want) {
		t.Fatalf("BoundCallerNames() = %v, want %v", got, want)
	}
	for _, name := range want {
		if !IsBoundCaller(name) {
			t.Errorf("IsBoundCaller(%q) = false", name)
		}
	}
	if IsBoundCaller("device-management") || IsBoundCaller("") {
		t.Fatal("IsBoundCaller admits a caller outside both lists")
	}
}

// A bound service caller's ceiling is what its credential can ever become. It must exist (or the
// mint refuses everything and the caller is pointless) and hold only authorities reserved to service
// tokens, never one a role can carry.
func TestBoundServiceCeilingsHoldOnlyReservedServiceAuthorities(t *testing.T) {
	reserved := map[Authority]bool{}
	for _, a := range reservedServiceAuthorities {
		reserved[a] = true
	}
	for _, name := range BoundServiceCallerNames() {
		ceiling, ok := ServiceCeiling(name)
		if !ok || len(ceiling) == 0 {
			t.Errorf("bound service caller %s has no ceiling", name)
			continue
		}
		for _, a := range ceiling {
			if !reserved[a] {
				t.Errorf("bound service caller %s has %s in its ceiling; only reserved service authorities are admitted", name, a)
			}
		}
	}
	if c, _ := ServiceCeiling(FleetManagerCaller); !slices.Equal(c, []Authority{IdentitySessionStanding}) {
		t.Fatalf("fleet-manager ceiling = %v, want [%s]", c, IdentitySessionStanding)
	}
}
