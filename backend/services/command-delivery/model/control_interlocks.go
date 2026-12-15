// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"strconv"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Use the command row identity across attempts, nonce rotation and handoff.
// Only dispatch reserves capacity. Enqueue has no command row yet.
func (api *Api) commandInterlock(tx *gorm.DB, active control.Activation, row controljournal.Row, id uint) error {
	if api.interlocks == nil {
		return nil
	}
	row.EffectID = "command/" + strconv.FormatUint(uint64(id), 10)
	if id == 0 {
		// Assign once per check, before the journal can retry the append.
		row.EffectID = "enqueue/" + uuid.NewString()
	}
	stamp, _ := controljournal.EvaluateInterlock(tx, &row, active, api.interlocks)
	api.controlBoundary(&row, active, stamp)
	api.ControlJournal.ObserveInterlock(row)
	switch row.Action {
	case control.ActionContinue:
		return nil
	case control.ActionRefuse:
		return rejected(RejectionCode(row.Decision.Reason), "a command precondition failed")
	default:
		return errControlDeferred
	}
}
