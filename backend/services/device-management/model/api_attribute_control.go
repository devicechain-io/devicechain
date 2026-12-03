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
	var coverage *ControlCoverage
	// A failed optional read rolls back to the savepoint. PostgreSQL handles
	// statement cancellation so it can keep the transaction and connection.
	db := tx.Session(&gorm.Session{NewDB: true, Context: controlFactContext(ctx)})
	err := db.Transaction(func(observe *gorm.DB) error {
		postgres := observe.Dialector.Name() == "postgres"
		var previous string
		if postgres {
			if err := observe.Raw("SELECT current_setting('statement_timeout')").Scan(&previous).Error; err != nil {
				return err
			}
			if err := observe.Exec("SET LOCAL statement_timeout = '5ms'").Error; err != nil {
				return err
			}
			if err := observe.Exec("LOCK TABLE control_claim_heads, control_claims, entity_group_memberships, entity_group_facet_refs IN ACCESS SHARE MODE NOWAIT").Error; err != nil {
				return err
			}
		}
		var err error
		coverage, err = controlCoverageOn(observe, []uint{id})
		if err != nil {
			return err
		}
		if postgres {
			var heads []ControlClaimHead
			if err := observe.Select("generation").Limit(1).Find(&heads).Error; err != nil {
				return err
			}
			if (len(heads) == 0 && coverage.Generation != 0) || (len(heads) > 0 && heads[0].Generation != coverage.Generation) {
				return errAttributeControlGeneration
			}
			return observe.Exec("SELECT set_config('statement_timeout', ?, true)", previous).Error
		}
		return nil
	})
	return start, coverage, err
}

var errAttributeControlGeneration = errors.New("claim generation changed during attribute observation")

func (api *Api) attributeControlRow(ctx context.Context, device uint, change AttributeChange, stamp control.Stamp,
	captured time.Time, coverage *ControlCoverage, readErr error) controljournal.Row {
	tenant, _ := core.TenantFromContext(ctx)
	effect := control.Effect{Stamp: stamp, Kind: control.KindOf(stamp)}
	decision := control.UnknownDecision(control.ReasonInvalidEvidence)
	switch {
	case errors.Is(readErr, ErrControlProtocolUnsupported):
		decision = control.UnknownDecision(control.ReasonUnsupportedProtocol)
	case errors.Is(readErr, errAttributeControlGeneration):
		decision = control.UnknownDecision(control.ReasonGenerationRaced)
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
		CapturedAt: captured, Decision: decision, Action: api.ControlJournal.Boundary(controljournal.StageAttributeObservation, decision),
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
		api.ControlJournal.Try(row)
	}
}
