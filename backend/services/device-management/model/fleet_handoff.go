// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"strings"

	"gorm.io/gorm"

	"github.com/devicechain-io/dc-microservice/actiongate"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/devicechain-io/dc-microservice/rdb"
)

// fleetHandoffKind describes a kind whose lines another service carries out. The line is reserved
// here (DISPATCHING), handed over by a key the other service answers once, and settled by what that
// service later reports. All such kinds keep their reservation in the line's ota_ columns, which the
// previous release already erases with the device and hands to a person when it must.
type fleetHandoffKind struct {
	// read and write are the other service's authorities over what this kind carries.
	read, write auth.Authority
	// sql selects the kind's operations.
	sql string
	// unanswered is the reason code of a reservation the other service never answered.
	unanswered, unansweredDetail string
}

var fleetHandoffKinds = map[string]fleetHandoffKind{
	FleetKindOTAAssign: {auth.ArtifactRead, auth.ArtifactWrite, fleetOTASQL,
		FleetOTAUnansweredCode, "the update service has not answered this handoff"},
	FleetKindCommandsSend: {auth.CommandRead, auth.CommandWrite, fleetCommandsSQL,
		FleetCommandUnansweredCode, "command delivery has not answered this handoff"},
}

// fleetHandoffSQL selects every operation of a handoff kind.
const fleetHandoffSQL = "(" + fleetOTASQL + ") OR (" + fleetCommandsSQL + ")"

func isFleetHandoffKind(kind string) bool {
	_, ok := fleetHandoffKinds[kind]
	return ok
}

// startAuthorities is what the approver must hold at start and keep holding while the change runs.
func (k fleetHandoffKind) startAuthorities() string {
	return fleetStartAuthorities + " " + string(k.write)
}

func fleetHandedOver(op *FleetOperation) bool {
	return isFleetHandoffKind(op.Kind) && op.TargetKind == fleetTargetKindDeviceList &&
		ledger.DriverProtocol(op.DriverProtocol) == fleetRequiredProtocol(op.Kind, fleetTargetKindDeviceList)
}

// fleetHandoffWired reports whether this process can reach the service that carries out the kind.
func (api *Api) fleetHandoffWired(kind string) bool {
	switch kind {
	case FleetKindOTAAssign:
		return api.OTAHandoff != nil
	case FleetKindCommandsSend:
		return api.CommandHandoff != nil
	}
	return false
}

// FleetHandoffActive reports whether new operations of the kind may start here.
func (api *Api) FleetHandoffActive(kind string) bool {
	return api.fleetHandoffWired(kind) && fleetKindExecutable(kind)
}

// fleetWiredHandoffs lists the kinds this process can hand over, in a fixed order.
func (api *Api) fleetWiredHandoffs() []string {
	var out []string
	for _, kind := range fleetKnownKinds {
		if api.fleetHandoffWired(kind) {
			out = append(out, kind)
		}
	}
	return out
}

// Filter before counting and paging. Omitting a kind filter must never expose what a handoff kind
// carries, or even include its row in the total.
func fleetVisibleOperations(ctx context.Context, db *gorm.DB) *gorm.DB {
	for _, kind := range fleetKnownKinds {
		if k, ok := fleetHandoffKinds[kind]; ok && auth.Authorize(ctx, k.read) != nil {
			db = db.Where("kind <> ?", kind)
		}
	}
	return db
}

func checkFleetHandoffRead(ctx context.Context, op *FleetOperation) error {
	if k, ok := fleetHandoffKinds[op.Kind]; ok {
		return auth.Authorize(ctx, k.read)
	}
	return nil
}

// FleetKindReadAuthority is the further authority reading a kind's operations takes, or "".
func FleetKindReadAuthority(kind string) auth.Authority { return fleetHandoffKinds[kind].read }

func sealedHandoffReplay(op *FleetOperation) (*FleetOperation, error) {
	if !fleetHandedOver(op) || op.Dispatch == FleetDispatchPlanning || op.ContractDigest == "" || op.PlanDigest == "" {
		return nil, fleetErr(FleetCodeConflict, "the operation has no complete seal")
	}
	return op, nil
}

// Check the actual token, including on approval handover under the operation
// fence. A claimed authority string in FleetApprover is not proof of a grant.
// A kind this service carries out itself needs nothing more than its caller checked.
func checkFleetHandoffWriter(ctx context.Context, kind, actor string) error {
	k, ok := fleetHandoffKinds[kind]
	if !ok {
		return nil
	}
	person, err := actiongate.AuthorizeApprover(ctx, auth.DeviceWrite)
	if err != nil {
		return err
	}
	c := person.Claims
	tenant, _ := core.TenantFromContext(ctx)
	if tenant == "" || c.Tenant != tenant || core.IsSystemContext(ctx) ||
		(actor != "" && actor != person.Principal) ||
		strings.HasPrefix(c.Username, auth.ServiceAccountSubjectPrefix) ||
		strings.HasPrefix(c.Subject, auth.ServiceAccountSubjectPrefix) {
		return auth.ErrForbidden
	}
	if err := auth.Authorize(ctx, auth.FleetOperate); err != nil {
		return err
	}
	return auth.Authorize(ctx, k.write)
}

// fleetUnitGenerations records the physical unit each named device is now, and returns how many it
// found. Where units are not tracked it records nothing.
func (api *Api) fleetUnitGenerations(tx *gorm.DB, tokens []string, into map[uint]int64) (int, error) {
	if api.Replacement == nil {
		return 0, nil
	}
	var units []unitDevice
	query := tx.Model(&Device{}).Select("devices.id, (?) AS unit_generation", unitGenerationQuery(tx, "devices.id"))
	if err := rdb.FindByKeys(query, &units, "token", tokens); err != nil {
		return 0, err
	}
	for _, unit := range units {
		into[unit.ID] = int64(unit.UnitGeneration)
	}
	return len(units), nil
}
