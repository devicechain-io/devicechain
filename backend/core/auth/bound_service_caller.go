// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package auth

import "sort"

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
// A bound service caller has no tenant plane: it calls an identity-plane operation of its own
// user-management, so svcclient hands it a token (Client.Token) and refuses it a tenant query.
var boundServiceCallers = map[string]struct{}{
	FleetManagerCaller: {},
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

func sortedNames(set map[string]struct{}) []string {
	out := make([]string, 0, len(set))
	for name := range set {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}
