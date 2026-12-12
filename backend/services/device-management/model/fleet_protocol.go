// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"github.com/devicechain-io/dc-microservice/ledger"
	"gorm.io/gorm"
)

// A protocol ceiling on its own does not make a kind or target executable.
// fleetDrivableSQL is the same predicate spelled for raw SQL: settlement uses it in its
// batched SQL and conditional writes. Keep the two in step.
// In joins these columns belong to the operation header.
const fleetDrivableSQL = "kind = '" + FleetKindConfigSet + "' AND driver_protocol = 1 AND target_kind = '" + fleetTargetKindDeviceList + "'"

func fleetDrivableScope(db *gorm.DB) *gorm.DB {
	return db.Where("kind = ? AND driver_protocol = ? AND target_kind = ?", FleetKindConfigSet, 1, fleetTargetKindDeviceList)
}

func fleetOperationDrivable(op *FleetOperation) bool {
	return fleetCanDrive(op.Kind, ledger.DriverProtocol(op.DriverProtocol), op.TargetKind)
}

func fleetCanDrive(kind string, protocol ledger.DriverProtocol, target string) bool {
	return kind == FleetKindConfigSet && protocol == 1 && target == fleetTargetKindDeviceList
}

// The dormant snapshot planner can expire and remove its own config.set plans.
const fleetSnapshotPlanSQL = "kind = '" + FleetKindConfigSet + "' AND driver_protocol = 2 AND target_kind = '" + fleetTargetKindSnapshot + "' AND snapshot_id IS NOT NULL"

func fleetIsSnapshotPlan(op *FleetOperation) bool {
	return op.Kind == FleetKindConfigSet && op.DriverProtocol == 2 && op.TargetKind == fleetTargetKindSnapshot && op.SnapshotId.Valid
}

// Only the original kind can share protocol 1 with its config-only workers.
func fleetRequiredProtocol(kind, target string) ledger.DriverProtocol {
	return ledger.RequiredProtocol(ledger.ProtocolFeatures{
		KindDispatch: kind != FleetKindConfigSet,
		Snapshot:     target == fleetTargetKindSnapshot,
	})
}
