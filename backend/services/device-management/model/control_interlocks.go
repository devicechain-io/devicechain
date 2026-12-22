// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"strconv"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"gorm.io/gorm"
)

// The owner chooses the kind and target from the locked posting attempt.
// Reserve once per line, regardless of the number of attributes it writes.
func (api *Api) fleetInterlock(tx *gorm.DB, tenant, device, kind string, lineID uint) (*controljournal.Reservation, *fleetDecision, error) {
	active, err := api.attributeActivation(tx, api.RDB.EvidencePlacementOf(tx.Statement.Context))
	if err != nil {
		return nil, nil, err
	}
	row := controljournal.Row{TenantId: tenant, Stage: controljournal.StageAttributeObservation,
		Device: device, Point: kind, Kind: control.KindBulk, EffectID: "fleet/" + strconv.FormatUint(uint64(lineID), 10)}
	stamp, slot := controljournal.EvaluateInterlock(tx, &row, active, api.interlocks)
	row.Action = attributeBoundary(api.ControlJournal, &row, active, stamp)
	api.ControlJournal.ObserveInterlock(row)
	switch row.Action {
	case control.ActionContinue:
		return slot, nil, nil
	case control.ActionRefuse:
		return nil, &fleetDecision{FleetPostingRefused, string(row.Decision.Reason), "a bulk change precondition failed"}, errPostDecided
	default:
		return nil, nil, errControlDeferred
	}
}
