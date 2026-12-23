// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"slices"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
)

const (
	// Dormant. Before registering ota.assign or writing the first OTA row:
	//   - Bind the eligibility mint to a device-management credential. Only then
	//     accept the service tenant from the verified request context.
	//   - Drain every v1.18 reader. Its shared ledger reads lack artifact:read
	//     checks even though it cannot drive protocol 4.
	FleetKindOTAAssign         = "ota.assign"
	FleetKindFacetsSet         = "facets.set"
	FleetKindDevicesSetEnabled = "devices.setEnabled"
	FleetKindGroupsMembership  = "groups.membership"
)

// fleetOperationAudit scopes journal writes to a single known operation kind.
// Keep the authority on the audit entry even after the operation is erased.
func fleetOperationAudit(tx *gorm.DB, kind string) *gorm.DB {
	if kind == FleetKindOTAAssign {
		return tx.WithContext(rdb.WithAuditReadAuthority(tx.Statement.Context, auth.ArtifactRead))
	}
	return tx
}

// fleetKnownKinds lists the operation kinds this build understands, including dormant Preview kinds.
var fleetKnownKinds = [...]string{FleetKindConfigSet, FleetKindDevicesSetEnabled, FleetKindFacetsSet, FleetKindGroupsMembership, FleetKindOTAAssign}

// FleetKindAvailability describes explicit-device execution on the answering build.
type FleetKindAvailability struct {
	Kind                   string
	RequiredDriverProtocol int32
	Available              bool
}

// FleetOperationKindAvailability includes planned kinds even while their drivers are dormant.
func FleetOperationKindAvailability(executable []string) []FleetKindAvailability {
	out := make([]FleetKindAvailability, 0, len(fleetKnownKinds))
	for _, kind := range fleetKnownKinds {
		protocol := fleetRequiredProtocol(kind, fleetTargetKindDeviceList)
		available := fleetCanDrive(kind, protocol, fleetTargetKindDeviceList) && slices.Contains(executable, kind)
		out = append(out, FleetKindAvailability{kind, int32(protocol), available})
	}
	return out
}

// fleetKind is a kind this area's engine posts.
type fleetKind string

func (k fleetKind) Name() string { return string(k) }

// Device-management registers the kinds it posts. Only config.set waits for device reports.
// A registration refused here is a wiring defect, so the process does not start with it.
func init() {
	for _, kind := range []fleetKind{FleetKindConfigSet, FleetKindFacetsSet, FleetKindDevicesSetEnabled} {
		if err := ledger.Register(kind); err != nil {
			panic(err)
		}
	}
}

// Keep admission, readiness and SQL worker selection on the same startup switch.
func registerFleetMembershipPreview() {
	if err := ledger.Register(fleetKind(FleetKindGroupsMembership)); err != nil {
		panic(err)
	}
	fleetDrivableSQL += " OR (" + fleetMembershipSQL + ")"
}
