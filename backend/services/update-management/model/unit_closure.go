// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"errors"
	"time"

	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/deviceidentity"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/unitswap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type UnitCloseResult string

const (
	UnitClosed        UnitCloseResult = "CLOSED"
	UnitAlreadyClosed UnitCloseResult = "ALREADY_CLOSED"
	UnitStillPending  UnitCloseResult = "STILL_PENDING"
)

// CloseUnit runs in the unitswap.Owner close transaction, after it has closed
// the admission gate. The caller must commit before acknowledging the result.
func (api *Api) CloseUnit(tx *gorm.DB, deviceID, outgoing uint) (UnitCloseResult, error) {
	ctx := tx.Statement.Context
	tenant, ok := core.TenantFromContext(ctx)
	_, scoped := auth.ScopeFromContext(ctx)
	if !api.PhysicalUnits || !ok || scoped || core.IsSystemContext(ctx) ||
		deviceidentity.ValidateID(uint64(deviceID)) != nil ||
		outgoing != 0 && deviceidentity.ValidateID(uint64(outgoing)) != nil {
		return UnitStillPending, unitswap.ErrBlocked
	}
	if _, ok := tx.Statement.ConnPool.(gorm.TxCommitter); !ok {
		return UnitStillPending, gorm.ErrInvalidTransaction
	}
	var gate unitswap.Gate
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("tenant_id = ? AND device_id = ?", tenant, deviceID).Take(&gate).Error
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		return UnitStillPending, nil
	case err != nil:
		return UnitStillPending, err
	case gate.Expected == outgoing && gate.Generation > outgoing && gate.ClosedAt != nil && gate.ReleasedAt == nil:
		// The owner has just closed this unit's gate, reserving the incoming generation.
	case gate.Generation > outgoing:
		return UnitAlreadyClosed, nil
	default:
		return UnitStillPending, nil
	}

	// NULL generations belong to the original unit when its logical row is pinned.
	const unit = "device_incarnation = ? AND COALESCE(unit_generation, 0) = ?"
	assignments := tx.Model(&UpdateAssignment{}).Where(unit, deviceID, outgoing)
	assignedIDs := assignments.Session(&gorm.Session{}).Select("id")
	attempts := tx.Model(&UpdateAttempt{}).Where("assignment_id IN (?)", assignedIDs)
	targets := tx.Model(&UpdateRolloutTarget{}).Where(
		"(("+unit+") AND status = ?) OR (assignment_id IN (?) AND status = ?)",
		deviceID, outgoing, TargetPending, assignedIDs, TargetDispatched)
	// Match the rollout driver's lock order: gate, rollout, target/assignment
	// work. Take rollout locks before changing any attempt a step counts.
	var locked []uint
	if err := tx.Model(&UpdateRollout{}).Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id IN (?)", targets.Session(&gorm.Session{}).Select("rollout_id")).Order("id").Pluck("id", &locked).Error; err != nil {
		return UnitStillPending, err
	}
	// Preserve the last reducer state (including UNKNOWN) as evidence. The
	// superseded assignment and platform reason close the attempt's lifecycle.
	const closed = "failure_platform AND failure_code = ?"
	end := attempts.Session(&gorm.Session{}).Where("state NOT IN ?", terminalAttemptStates()).Where("NOT ("+closed+")", CodeDeviceReplaced).
		Updates(map[string]any{"failure_code": CodeDeviceReplaced, "failure_platform": true, "version": gorm.Expr("version + 1")})
	if end.Error != nil {
		return UnitStillPending, end.Error
	}
	settle := targets.Where("status = ? OR assignment_id IN (?)", TargetPending,
		attempts.Where(closed, CodeDeviceReplaced).Select("assignment_id")).
		Updates(map[string]any{"status": TargetSkipped, "skip_code": CodeDeviceReplaced, "skip_detail": "the physical unit was replaced"})
	if settle.Error != nil {
		return UnitStillPending, settle.Error
	}
	retire := assignments.Where("superseded_at IS NULL").Update("superseded_at", rdb.WallNowExpr(tx, time.Now))
	if retire.Error != nil {
		return UnitStillPending, retire.Error
	}
	// The installed projection is keyed by logical incarnation. Its writers
	// share this gate, so an in-flight observation of A cannot repopulate it.
	clear := tx.Where("device_incarnation = ?", deviceID).Delete(&DeviceInstalledComponent{})
	if clear.Error != nil {
		return UnitStillPending, clear.Error
	}
	if end.RowsAffected+settle.RowsAffected+retire.RowsAffected+clear.RowsAffected == 0 {
		return UnitAlreadyClosed, nil
	}
	return UnitClosed, nil
}

func (a UpdateAttempt) closedForReplacement() bool {
	return a.FailurePlatform && a.FailureCode == CodeDeviceReplaced
}
