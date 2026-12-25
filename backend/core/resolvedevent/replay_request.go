// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package resolvedevent

import (
	"time"

	"github.com/devicechain-io/dc-microservice/streams"
)

// ReplayResolveRequest describes a verified record inside the resolver. Only the
// archive reference is passed to the broker client.
type ReplayResolveRequest struct {
	Tenant       string
	Provenance   *PFailureProvenance
	Source       string
	Payload      []byte `json:"-"`
	ValidateOnly bool
	// Admitted is when the platform received the message, from the archived payload.
	Admitted time.Time `json:"-"`
	Archive  streams.ReplayArchiveRef
}

type ReplayResolveResponse struct {
	Device      ReplayDevice
	Detail      string
	NewReason   uint
	Resolved    []byte `json:"-"`
	Unavailable bool
}
