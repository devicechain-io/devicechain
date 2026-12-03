// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package resolvedevent

// ReplayResolveRequest is carried solely over the area-restricted broker request subject.
// For a read-only device check, omit Payload. The caller has verified the archive against
// its failed-event index before requesting resolution.
type ReplayResolveRequest struct {
	Tenant       string
	Provenance   *PFailureProvenance
	Source       string
	Payload      []byte `json:"-"`
	ValidateOnly bool
}

type ReplayResolveResponse struct {
	Device      ReplayDevice
	Detail      string
	NewReason   uint
	Resolved    []byte `json:"-"`
	Unavailable bool
}
