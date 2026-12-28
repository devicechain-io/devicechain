// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package auth

import "sort"

// DispatchReconcilerCaller is the service-token subject of the workload that resolves dispatch
// attempts whose holder is gone. It equals handoff.WorkloadReconciler.
const DispatchReconcilerCaller = "dispatch-reconciler"

// FleetOTACaller is device-management's bound subject for the tenant OTA peer.
const FleetOTACaller = "fleet-ota"

// BoardReportCaller is the subject notification-management uses for board reports, and for nothing
// else (core/boardreport). Its other calls keep that area's own name and the shared secret.
const BoardReportCaller = "board-report"

// FleetCommandsCaller is device-management's bound subject for bulk command changes.
const FleetCommandsCaller = "fleet-commands"

// The BOUND SERVICE callers: callers that obtain service tokens only through the bound mint
// (AreaServiceTokenPath), under the same three rules as an area-bound area (the subject is the
// caller whose mounted credential matched, the ceiling is enforced, the shared secret is not read),
// but that are not areas of an instance.
//
// They are a list of their own, not entries in areaBoundCallers, because being area-bound means far
// more than the mint: an area-bound area gets a reduced instance document, a database login of its
// own, an area-mint Secret written by dcctl and mounts in the instance chart, and can be disabled.
// None of that applies to a caller that is not part of the data plane, and the instance chart must
// render nothing for one.
//
// A data-plane user-management serves these names too, and matches none of them: nothing mounts a
// credential for them there (AreaMintCredentialFile under AreaMintCredentialDir), so a request
// presenting any credential is answered as from nobody. Only the deployment that runs the caller
// mounts its credential, into the caller and its own user-management.
//
// The dispatch reconciler is the exception to come. It belongs to an instance and calls
// command-delivery for a tenant, so its deployment, its credential mount and a client for that call
// are still to be built. Until then nothing can mint as it, which is the point of listing it: the
// shared secret must never be the way.
//
// The two fleet peers and the board-report caller belong to an instance too: device-management and
// notification-management host them. The instance chart mounts each one's credential into its host
// and user-management alone, once dcctl has written and stamped it.
//
// svcclient permits tenant queries for the fleet peers and the board-report caller. Other bound
// callers use explicit tokens.
var boundServiceCallers = map[string]struct{}{
	BoardReportCaller:        {},
	FleetManagerCaller:       {},
	FleetOTACaller:           {},
	FleetCommandsCaller:      {},
	DispatchReconcilerCaller: {},
}

// BoundServiceCallerNames returns the bound service callers, sorted.
func BoundServiceCallerNames() []string {
	return sortedNames(boundServiceCallers)
}

// IsBoundServiceCaller reports whether name is a bound service caller. The match is exact.
func IsBoundServiceCaller(name string) bool {
	_, ok := boundServiceCallers[name]
	return ok
}

// BoundCallerNames returns every caller the bound mint serves, sorted: the area-bound areas and the
// bound service callers.
func BoundCallerNames() []string {
	out := append(AreaBoundCallerNames(), BoundServiceCallerNames()...)
	sort.Strings(out)
	return out
}

// IsBoundCaller reports whether name mints only through the bound mint. The match is exact.
func IsBoundCaller(name string) bool {
	return IsAreaBoundCaller(name) || IsBoundServiceCaller(name)
}

// IsFleetPeer reports whether name is one of device-management's bound peers on another area's
// tenant plane.
func IsFleetPeer(name string) bool {
	return name == FleetOTACaller || name == FleetCommandsCaller
}

func sortedNames(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for name := range set {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}
