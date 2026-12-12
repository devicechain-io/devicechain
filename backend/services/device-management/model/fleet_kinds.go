// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"slices"

	"github.com/devicechain-io/dc-microservice/ledger"
)

const (
	FleetKindFacetsSet         = "facets.set"
	FleetKindDevicesSetEnabled = "devices.setEnabled"
	FleetKindGroupsMembership  = "groups.membership"
)

// FleetKindAvailability describes explicit-device execution on the answering build.
type FleetKindAvailability struct {
	Kind                   string
	RequiredDriverProtocol int32
	Available              bool
}

// FleetOperationKindAvailability includes planned kinds even while their drivers are dormant.
func FleetOperationKindAvailability(executable []string) []FleetKindAvailability {
	kinds := []string{FleetKindConfigSet, FleetKindDevicesSetEnabled, FleetKindFacetsSet, FleetKindGroupsMembership}
	out := make([]FleetKindAvailability, 0, len(kinds))
	for _, kind := range kinds {
		protocol := fleetRequiredProtocol(kind, fleetTargetKindDeviceList)
		available := fleetCanDrive(kind, protocol, fleetTargetKindDeviceList) && slices.Contains(executable, kind)
		out = append(out, FleetKindAvailability{kind, int32(protocol), available})
	}
	return out
}

// fleetKind is a kind this area's engine posts.
type fleetKind string

func (k fleetKind) Name() string { return string(k) }

// Device-management is the only area that registers a kind: config.set is posted by the driver,
// settled by the reconciler and the deadline pass, and reversed by a reversal, all in this area.
// A registration refused here is a wiring defect, so the process does not start with it.
func init() {
	if err := ledger.Register(fleetKind(FleetKindConfigSet)); err != nil {
		panic(err)
	}
}
