// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"fmt"
	"strings"

	"github.com/devicechain-io/dc-device-management/config"
	"github.com/devicechain-io/dc-microservice/ledger"
	"gorm.io/gorm"
)

// ConfigureFleetMembershipPreview runs once before serving or starting workers.
// Enable only after every group deleter takes the membership lock. The attribute
// writer guard cannot establish that all old deleters have drained.
func ConfigureFleetMembershipPreview(getenv func(string) string) error {
	enabled, err := config.FleetMembershipPreviewEnabled(getenv)
	if err != nil {
		return err
	}
	if enabled {
		registerFleetMembershipPreview()
	}
	return nil
}

// A protocol ceiling on its own does not make a kind or target executable.
// Keep the SQL and Go predicates in step. Report settlement uses only the config arm.
// In joins these columns belong to the operation header.
var fleetConfigSettlementSQL, fleetDrivableSQL = fleetProtocolSQL()

func fleetProtocolSQL() (string, string) {
	protocols := "1"
	if attributeClaimsEnabled {
		protocols = "1, 2"
	}
	protocol := fmt.Sprintf("driver_protocol IN (%s, %d, %d)", protocols, ledger.StandingApprovalProtocol, ledger.OutcomeProtocol)
	config := "kind = '" + FleetKindConfigSet + "' AND " + protocol + " AND target_kind = '" + fleetTargetKindDeviceList + "'"
	drive := "(" + config + fmt.Sprintf(" AND (driver_protocol <> %d OR intent_permit_id IS NOT NULL)", ledger.OutcomeProtocol) + ") OR (kind IN ('" + FleetKindFacetsSet + "', '" + FleetKindDevicesSetEnabled + "') AND driver_protocol = 2 AND target_kind = '" + fleetTargetKindDeviceList + "')"
	if attributeClaimsEnabled && facetClaimsEnabled {
		drive += " OR (kind = '" + FleetKindFacetsSet + "' AND driver_protocol = 3 AND target_kind = '" + fleetTargetKindDeviceList + "')"
	}
	// Already posted patches still need evidence after activation is lost.
	// Keep this arm out of drive, scalar export and bulk resolution.
	snapshot := "kind = '" + FleetKindConfigSet + "' AND target_kind = '" + fleetTargetKindSnapshot + "'" +
		" AND driver_protocol = 2 AND contract_version = 2 AND snapshot_id > 0 AND planning_spec IS NOT NULL" +
		" AND plan_digest <> '' AND contract_digest <> '' AND dispatch IN " + fleetSettlementFastDispatch
	return "(" + config + ") OR (" + snapshot + ")", drive
}

const fleetMembershipSQL = "kind = '" + FleetKindGroupsMembership + "' AND driver_protocol = 2 AND target_kind = '" + fleetTargetKindDeviceList + "'"

// Disabling Preview stops execution, but the same explicit-list rows still need
// cancellation, expiry and retention. Keep this in step with fleetCanMaintain.
func fleetMaintenanceSQL() string {
	return "(" + fleetDrivableSQL + ") OR (" + fleetMembershipSQL + ")"
}

func fleetDrivableScope(db *gorm.DB) *gorm.DB {
	return db.Where("(" + fleetDrivableSQL + ")")
}

func fleetErasureScope(db *gorm.DB) *gorm.DB {
	return db.Where("((" + fleetDrivableSQL + ") OR " + fleetHandoffSQL + ")")
}

func fleetConfigSettlementScope(db *gorm.DB) *gorm.DB {
	return db.Where("(" + fleetConfigSettlementSQL + ")")
}

func fleetOperationDrivable(op *FleetOperation) bool {
	return fleetCanDrive(op.Kind, ledger.DriverProtocol(op.DriverProtocol), op.TargetKind)
}

func fleetCanDrive(kind string, protocol ledger.DriverProtocol, target string) bool {
	return fleetCanMaintain(kind, protocol, target) && (kind != FleetKindGroupsMembership || ledger.Executable(kind))
}

func fleetOperationMaintainable(op *FleetOperation) bool {
	return fleetCanMaintain(op.Kind, ledger.DriverProtocol(op.DriverProtocol), op.TargetKind)
}

func fleetCanMaintain(kind string, protocol ledger.DriverProtocol, target string) bool {
	return target == fleetTargetKindDeviceList && ((kind == FleetKindConfigSet && (protocol == 1 || protocol == fleetProtocolIntent || protocol == ledger.OutcomeProtocol || attributeClaimsEnabled && protocol == 2)) ||
		(fleetServerAppliedKind(kind) && protocol == 2) ||
		(kind == FleetKindFacetsSet && attributeClaimsEnabled && facetClaimsEnabled && protocol == 3))
}

func fleetServerAppliedKind(kind string) bool {
	return kind == FleetKindFacetsSet || kind == FleetKindDevicesSetEnabled || kind == FleetKindGroupsMembership
}

func fleetUsesDeviceReports(op *FleetOperation) bool {
	return op.Kind == FleetKindConfigSet && fleetOperationDrivable(op)
}

// A reservation written by this release records whether losing the policy
// projection must hold the write. One written by an older release leaves the
// column NULL, and for those the claims-specific explicit-list protocol is the
// only record of it, so NULL keeps the older rule and never reads as "not
// required". Facets already use protocol 2 without claims.
func fleetRequiresControlClaims(op *FleetOperation) bool {
	if op.ClaimsRequired.Valid {
		return op.ClaimsRequired.Bool
	}
	return (op.Kind == FleetKindConfigSet || op.Kind == FleetKindFacetsSet) && op.TargetKind == fleetTargetKindDeviceList &&
		ledger.DriverProtocol(op.DriverProtocol) == fleetProtocolFor(op.Kind, op.TargetKind, true)
}

// Snapshot execution is separate from explicit-list discovery. In particular,
// fleetMaintenanceSQL also feeds ordinary expiry, which must never consume
// a planner reservation, partial copy or READY seal.
const fleetSnapshotV2SQL = "kind = 'config.set' AND driver_protocol = 2 AND target_kind = 'SNAPSHOT' AND snapshot_id IS NOT NULL AND contract_version = 2 AND planning_spec IS NOT NULL"

func fleetSnapshotV2(op *FleetOperation) bool {
	return fleetIsSnapshotPlan(op) && op.TargetKind == fleetTargetKindSnapshot &&
		op.ContractVersion == ledger.SnapshotPlanContractVersion && op.PlanningSpec.Valid
}

// fleetMonitoredScope is what the bulk-change gauges count: every operation this release
// drives, every snapshot operation whether or not activation is open right now, and every bulk
// command change whether or not this replica can reach command-delivery. A withdrawn census, an
// unconverged replica or a missing credential must not make running work vanish from them.
// Firmware assignment is left out: it waits for devices between lines by design, which the
// not-advancing age would report as a stall.
func fleetMonitoredScope(db *gorm.DB) *gorm.DB {
	return db.Where("(" + fleetDrivableSQL + ") OR (" + fleetSnapshotV2SQL + ") OR (" + fleetCommandsSQL + ")")
}

func (api *Api) fleetExecutableScope(db *gorm.DB) *gorm.DB {
	scope := "(" + fleetDrivableSQL + ")"
	if api.snapshotActivated() {
		scope += " OR (" + fleetSnapshotV2SQL + " AND active_wave IS NOT NULL)"
	}
	for _, kind := range api.fleetWiredHandoffs() {
		scope += " OR (" + fleetHandoffKinds[kind].sql + ")"
	}
	return db.Where("(" + scope + ")")
}

const fleetOTASQL = "kind = '" + FleetKindOTAAssign + "' AND driver_protocol = 4 AND target_kind = '" + fleetTargetKindDeviceList + "'"
const fleetCommandsSQL = "kind = '" + FleetKindCommandsSend + "' AND driver_protocol = 5 AND target_kind = '" + fleetTargetKindDeviceList + "'"

func (api *Api) fleetDriverScope(db *gorm.DB) *gorm.DB {
	db = api.fleetExecutableScope(db)
	kinds := api.fleetWiredHandoffs()
	if len(kinds) == 0 {
		return db.Where("dispatch = ?", FleetDispatchRunning)
	}
	return api.fleetHandoffDriverScope(db, kinds...)
}

// fleetOrdinaryDriverScope is the driver's scope for every kind it posts itself: exactly the predicate
// of a service with no handoff wired, so ordinary operations never pay for a handoff term.
func (api *Api) fleetOrdinaryDriverScope(db *gorm.DB) *gorm.DB {
	scope := "(" + fleetDrivableSQL + ")"
	if api.snapshotActivated() {
		scope += " OR (" + fleetSnapshotV2SQL + " AND active_wave IS NOT NULL)"
	}
	return db.Where("("+scope+")").Where("dispatch = ?", FleetDispatchRunning)
}

// fleetHandoffOnlyDriverScope is one handoff kind's part of fleetDriverScope, for a query of its own.
func (api *Api) fleetHandoffOnlyDriverScope(kind string) func(*gorm.DB) *gorm.DB {
	return func(db *gorm.DB) *gorm.DB {
		// The literal evidence predicate is the partial index's own (ix_fleet_operations_ota_open and
		// ix_fleet_operations_commands_open): an operation the driver still has work for is OPEN, and the
		// index holds only those, so the pass reads them and not the retained headers.
		return api.fleetHandoffDriverScope(db.Where("("+fleetHandoffKinds[kind].sql+") AND evidence = 'OPEN'"), kind)
	}
}

func (api *Api) fleetHandoffDriverScope(db *gorm.DB, kinds ...string) *gorm.DB {
	// Closing admission suppresses new reservations, but the worker still
	// needs the original operation to recover a committed handoff or attempt.
	running, handed := "dispatch = ?", make([]string, len(kinds))
	for i, kind := range kinds {
		handed[i] = "(" + fleetHandoffKinds[kind].sql + ")"
		if !api.FleetHandoffActive(kind) {
			running += " AND NOT " + handed[i]
		}
	}
	lines := fleetSettlementTable(db, "FleetOperationLine")
	return db.Where("(("+running+") OR (("+strings.Join(handed, " OR ")+") AND evidence = 'OPEN' AND (dispatch IN ('ABORTED','DISPATCHED') OR "+
		"(dispatch IN ('RUNNING','PAUSED') AND EXISTS (SELECT 1 FROM "+lines+
		" l WHERE l.tenant_id = fleet_operations.tenant_id AND l.operation_id = fleet_operations.id AND "+fleetOTAUnresolved+")))))", FleetDispatchRunning)
}

// The snapshot planner can expire and remove its own config.set plans.
// v1.16 checks the exact target kind both at discovery and after taking
// the fence. Keep the PLANNING charge but exclude that worker mid-drop.
const fleetTargetKindSnapshotCleanup = "SNAPSHOT_CLEANUP"

const fleetSnapshotPlanSQL = "kind = '" + FleetKindConfigSet + "' AND driver_protocol = 2 AND snapshot_id IS NOT NULL AND " +
	"(target_kind = '" + fleetTargetKindSnapshot + "' OR (target_kind = '" + fleetTargetKindSnapshotCleanup + "' AND dispatch = 'PLANNING'))"

func fleetIsSnapshotPlan(op *FleetOperation) bool {
	return op.Kind == FleetKindConfigSet && op.DriverProtocol == 2 && op.SnapshotId.Valid &&
		(op.TargetKind == fleetTargetKindSnapshot || op.TargetKind == fleetTargetKindSnapshotCleanup && op.Dispatch == FleetDispatchPlanning)
}

// fleetProtocolIntent is the protocol of a bulk change an acting intent started. Each of its lines
// asks intentLineGate before it is applied, which is why no older driver may post one.
const fleetProtocolIntent = ledger.StandingApprovalProtocol

func fleetIntentStarted(op *FleetOperation) bool {
	return ledger.DriverProtocol(op.DriverProtocol) == fleetProtocolIntent || outcomeWave(op)
}

// Snapshot discovery requires the complete feature set even for a one-key
// patch without explicit waves. This does not grant permission to drive it.
func fleetRequiredProtocol(kind, target string) ledger.DriverProtocol {
	return fleetProtocolFor(kind, target, false)
}

func fleetProtocolFor(kind, target string, claims bool) ledger.DriverProtocol {
	snapshot := target == fleetTargetKindSnapshot
	return ledger.RequiredProtocol(ledger.ProtocolFeatures{
		OTAAssignment:  kind == FleetKindOTAAssign,
		CommandHandoff: kind == FleetKindCommandsSend,
		ControlClaims:  claims,
		KindDispatch:   kind != FleetKindConfigSet,
		Snapshot:       snapshot,
		Counters:       snapshot,
		Waves:          snapshot,
		MultiKey:       snapshot,
	})
}
