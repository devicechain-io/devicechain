// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

// Package buildingwriter recognizes the baseline device-management writer protocol.
package buildingwriter

import (
	"errors"

	"github.com/devicechain-io/dc-microservice/userclient"
)

// Pending is the uncoded refusal from the v2.2 building writer before the
// model runs. The client redacts messages from Error(), but retains them on
// the GraphQL envelope. A transport error with the same text is ambiguous.
const Pending = "building writes require a confirmed single-release pod inventory"

// InventoryPending accepts only a single, uncoded pre-write refusal.
func InventoryPending(err error) bool {
	refusal, ok := errors.AsType[*userclient.GraphQLError](err)
	return ok && len(refusal.Messages) == 1 && refusal.Messages[0] == Pending &&
		len(refusal.Codes) == 1 && refusal.Codes[0] == ""
}
