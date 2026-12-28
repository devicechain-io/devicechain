// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"slices"
	"testing"
)

// The bound service list is closed. Adding a caller is a decision of its own. The dispatch
// reconciler is listed before the deployment that will mount its credential, so that the shared
// secret can never mint it.
func TestBoundServiceCallersAreExactlyTheListed(t *testing.T) {
	want := []string{BoardReportCaller, DispatchReconcilerCaller, FleetCommandsCaller, FleetManagerCaller, FleetOTACaller}
	if got := BoundServiceCallerNames(); !slices.Equal(got, want) {
		t.Fatalf("BoundServiceCallerNames() = %v, want %v", got, want)
	}
	if !IsBoundServiceCaller(DispatchReconcilerCaller) || !IsBoundCaller(DispatchReconcilerCaller) {
		t.Fatal("the dispatch reconciler is not a bound service caller")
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

// Recovery and ordinary dispatch never share an authority: the reconciler holds only its own, and
// no other caller's ceiling contains it.
func TestOnlyTheReconcilerMayReconcile(t *testing.T) {
	if c, _ := ServiceCeiling(DispatchReconcilerCaller); !slices.Equal(c, []Authority{CommandReconcile}) {
		t.Fatalf("dispatch-reconciler ceiling = %v, want [%s]", c, CommandReconcile)
	}
	for _, name := range ServiceCallerNames() {
		if c, _ := ServiceCeiling(name); name != DispatchReconcilerCaller && slices.Contains(c, CommandReconcile) {
			t.Errorf("%s may request %s", name, CommandReconcile)
		}
	}
	if ValidAuthority(string(CommandReconcile)) || !ValidServiceAuthority(string(CommandReconcile)) {
		t.Fatal("command:reconcile must be reserved to service tokens, never grantable to a role")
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

// Reading as a report's owner belongs to the board-report caller alone: no other ceiling holds it,
// notification-management's own included, and no role can name it.
func TestOnlyTheBoardReportCallerMayAskForReportTokens(t *testing.T) {
	if c, _ := ServiceCeiling(BoardReportCaller); !slices.Equal(c, []Authority{ReportToken}) {
		t.Fatalf("board-report ceiling = %v, want [%s]", c, ReportToken)
	}
	for _, name := range ServiceCallerNames() {
		if c, _ := ServiceCeiling(name); name != BoardReportCaller && slices.Contains(c, ReportToken) {
			t.Errorf("%s may request %s", name, ReportToken)
		}
	}
	if ValidAuthority(string(ReportToken)) || !ValidServiceAuthority(string(ReportToken)) {
		t.Fatal("report:token must be reserved to service tokens, never grantable to a role")
	}
}

// The fleet handoff grant stands in for a boot proof on the replacement exchange: no role can name
// it, and only the bound OTA peer's ceiling holds it.
func TestOnlyTheOTAPeerMayHoldTheFleetHandoff(t *testing.T) {
	if ValidAuthority(string(OTAFleetHandoff)) || slices.Contains(Authorities(), string(OTAFleetHandoff)) {
		t.Fatal("ota:fleet-handoff must never be grantable to a role")
	}
	for _, name := range ServiceCallerNames() {
		if c, _ := ServiceCeiling(name); slices.Contains(c, OTAFleetHandoff) != (name == FleetOTACaller) {
			t.Errorf("%s: ceiling %v", name, c)
		}
	}
	if !IsBoundServiceCaller(FleetOTACaller) {
		t.Fatal("the shared secret must not mint the OTA peer")
	}
}

// A holder of the command handoff sends commands in a person's name, so no role can carry it and
// only device-management's bound peer may ask for it.
func TestOnlyTheCommandPeerMayHoldTheCommandHandoff(t *testing.T) {
	if ValidAuthority(string(CommandFleetHandoff)) || !ValidServiceAuthority(string(CommandFleetHandoff)) {
		t.Fatal("command:fleet-handoff must be reserved to service tokens")
	}
	for _, name := range ServiceCallerNames() {
		if c, _ := ServiceCeiling(name); slices.Contains(c, CommandFleetHandoff) != (name == FleetCommandsCaller) {
			t.Errorf("%s: ceiling %v", name, c)
		}
	}
	if !IsBoundServiceCaller(FleetCommandsCaller) {
		t.Fatal("the shared secret must not mint the command peer")
	}
}
