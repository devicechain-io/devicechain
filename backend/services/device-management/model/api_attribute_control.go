// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"gorm.io/gorm"
)

func (api *Api) captureAttributeControl(ctx context.Context, tx *gorm.DB, entityType string, id uint,
	ops AttributePatch) (time.Time, *ControlCoverage, error) {
	if api.ControlJournal == nil {
		return time.Time{}, nil, nil
	}
	shared := false
	for _, op := range ops {
		shared = shared || attributeOriginStamped(entityType, op.Scope)
	}
	if !shared {
		return time.Time{}, nil, nil
	}
	start := time.Now()
	if tx.Dialector.Name() != "sqlite" {
		// A claim or membership change can commit independently of this
		// transaction. Certifying a snapshot here would require a lock on
		// the effect path, so report that freshness could not be established.
		return start, nil, errAttributeControlGeneration
	}
	db := tx.Session(&gorm.Session{NewDB: true, Context: controlFactContext(ctx)})
	coverage, err := controlCoverageOn(db, []uint{id})
	return start, coverage, err
}

var errAttributeControlGeneration = errors.New("claim coverage is unverified at the attribute write boundary")

func (api *Api) attributeControlRow(ctx context.Context, device uint, change AttributeChange, stamp control.Stamp,
	captured time.Time, coverage *ControlCoverage, readErr error) controljournal.Row {
	tenant, _ := core.TenantFromContext(ctx)
	effect := control.Effect{Stamp: stamp, Kind: control.KindOf(stamp)}
	decision := control.UnknownDecision(control.ReasonInvalidEvidence)
	switch {
	case errors.Is(readErr, ErrControlProtocolUnsupported):
		decision = control.UnknownDecision(control.ReasonUnsupportedProtocol)
	case errors.Is(readErr, errAttributeControlGeneration):
		decision = control.UnknownDecision(control.ReasonWriteBoundaryUnverified)
	case readErr != nil:
		decision = controljournal.ClaimReadFailure(readErr)
	case coverage != nil:
		if deviceCoverage := coverage.Devices[device]; deviceCoverage != nil {
			admission, err := deviceCoverage.Admit(effect, change.Key, coverage.At)
			switch {
			case err != nil:
			case !coverage.At.Add(time.Since(captured)).Before(admission.ValidUntil):
				decision = control.UnknownDecision(control.ReasonVerdictExpired)
			case admission.Undecided:
				decision = control.UnknownDecision(control.ReasonUnresolvedScope)
			default:
				decision = control.DecisionFromVerdict(admission.Verdict)
				decision.ValidUntil = &admission.ValidUntil
			}
		}
		decision.ObservedAt = &coverage.At
		decision.Generation, decision.GenerationFrom = &coverage.Generation, control.GenerationSnapshot
	}
	return controljournal.Row{TenantId: tenant, Stage: controljournal.StageAttributeObservation,
		EffectID: fmt.Sprintf("attribute/%d/%d", device, change.Generation), Point: change.Key,
		Device: strconv.FormatUint(uint64(device), 10), Class: stamp.Class, Kind: effect.Kind, Writer: stamp.Writer,
		CapturedAt: captured, Decision: decision,
		Baseline: controljournal.BaselineCommitted}
}

func (api *Api) publishAttributeControl(receipt *AttributeReceipt, stableID string) {
	if receipt == nil {
		return
	}
	for _, row := range receipt.controlRows {
		if stableID != "" {
			row.EffectID = stableID
		}
		row.Action = api.ControlJournal.Boundary(row.Stage, row.Decision)
		api.ControlJournal.Try(row)
	}
}
