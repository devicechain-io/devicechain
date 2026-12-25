// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql"
	"errors"
	"strconv"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const fleetEventWaveOpened = "WAVE_OPENED"

var errFleetWaveState = errors.New("inconsistent fleet snapshot wave counters")

func (b FleetOperationCountBuckets) postingPending() bool {
	return b.Planned != 0 || b.Dispatching != 0 || b.PostingUnknown != 0
}

func (b FleetOperationCountBuckets) covers(size int32) bool {
	return size > 0 && b.Planned+b.Posted+b.Refused+b.Skipped+b.Cancelled+b.Dispatching+b.PostingUnknown == int64(size) &&
		b.PostTimeRefusals <= b.Refused && b.Failures >= b.PostTimeRefusals &&
		b.AwaitingEvidence+b.Ambiguities+b.Failures-b.PostTimeRefusals <= b.Posted
}

func fleetSnapshotCounts(db *gorm.DB, op *FleetOperation) (FleetOperationCountBuckets, error) {
	striped, err := fleetStriped(db, op)
	if err != nil {
		return FleetOperationCountBuckets{}, err
	}
	if striped {
		_, total, err := fleetCheckedWaves(db, op, true)
		return total, err
	}
	return fleetLegacyCounts(db, op)
}

func fleetLegacyCounts(db *gorm.DB, op *FleetOperation) (FleetOperationCountBuckets, error) {
	var total FleetOperationCounter
	if !fleetIsSnapshotPlan(op) || !op.PlanningSpec.Valid {
		return total.FleetOperationCountBuckets, errFleetWaveState
	}
	if err := db.Where("operation_id = ?", op.ID).Take(&total).Error; err != nil {
		return total.FleetOperationCountBuckets, err
	}
	if !total.covers(op.TargetCount) {
		return total.FleetOperationCountBuckets, errFleetWaveState
	}
	return total.FleetOperationCountBuckets, nil
}

func (b FleetOperationCountBuckets) pauseReason(op *FleetOperation) string {
	if limit := op.EffFailureThreshold; limit.Valid && b.Failures >= int64(limit.Int32) {
		return FleetPauseFailureThreshold
	}
	if limit := op.EffAmbiguityThreshold; limit.Valid && b.Ambiguities >= int64(limit.Int32) {
		return FleetPauseAmbiguity
	}
	return ""
}

// Unlocked hints only. An empty due query says nothing about retries. While
// waiting for evidence avoid taking the control fence on every replica's tick.
func fleetDriveWork(db *gorm.DB, op *FleetOperation) (post, finish bool, err error) {
	if op.TargetKind != fleetTargetKindSnapshot {
		remains, err := fleetPlannedRemains(db, op.ID)
		if err != nil || remains || !fleetOTAExplicit(op) {
			return remains, !remains, err
		}
		var ids []uint
		err = fleetOTAPendingLines(db, op.ID).Limit(1).Pluck("id", &ids).Error
		return false, len(ids) == 0, err
	}
	if !op.ActiveWave.Valid || op.ActiveWave.Int32 < 0 {
		return false, false, errFleetWaveState
	}
	// Read both levels at one snapshot. A post or erasure committing
	// between two READ COMMITTED queries could otherwise look like drift.
	var waves []FleetOperationWave
	var counts FleetOperationCountBuckets
	err = db.Transaction(func(tx *gorm.DB) error {
		waves, counts, err = fleetCheckedWaves(tx, op, false)
		return err
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return false, false, err
	}
	wave := waves[op.ActiveWave.Int32]
	if wave.DrainedAt.Valid || (counts.postingPending() && counts.pauseReason(op) != "") {
		return false, true, nil // stale epoch or a possible pause, recheck under the fence
	}
	if wave.Planned > 0 {
		return true, false, nil
	}
	last := int(op.ActiveWave.Int32)+1 == len(waves)
	return false, !wave.postingPending() && (wave.AwaitingEvidence == 0 || last), nil
}

// Check the bounded frozen partition against the operation total before
// posting or changing waves. Erasure doesn't take fleetControl's fence, so
// under the fence lock the counter first, in the trigger's lock order.
// No line locks may be taken afterwards.
func fleetCheckedWaves(tx *gorm.DB, op *FleetOperation, underFence bool) ([]FleetOperationWave, FleetOperationCountBuckets, error) {
	var total FleetOperationCountBuckets
	striped, err := fleetStriped(tx, op)
	if err != nil {
		return nil, total, err
	}
	if !striped {
		counter := tx
		if underFence {
			counter = tx.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		total, err = fleetLegacyCounts(counter, op)
		if err != nil {
			return nil, total, err
		}
	}
	var waves []FleetOperationWave
	if err := tx.Where("operation_id = ?", op.ID).Order("wave_no").Limit(21).Find(&waves).Error; err != nil {
		return nil, total, err
	}
	if striped {
		total, err = fleetFoldStripes(tx, op, waves, underFence)
		if err != nil {
			return nil, total, err
		}
		if !total.covers(op.TargetCount) {
			return nil, total, errFleetWaveState
		}
	}
	active := int32(-1)
	if op.ActiveWave.Valid {
		active = op.ActiveWave.Int32
		if active < 0 || int(active) >= len(waves) {
			return nil, total, errFleetWaveState
		}
		if !underFence && waves[active].DrainedAt.Valid {
			return waves, total, nil // another driver may have advanced since discovery
		}
	}
	var sum FleetOperationCountBuckets
	for i, w := range waves {
		if i >= 20 || w.WaveNo != int32(i) || !w.covers(w.FrozenSize) ||
			w.OpenedAt.Valid != (w.WaveNo <= active) || w.DrainedAt.Valid != (w.WaveNo < active) ||
			w.WaveNo < active && (w.postingPending() || w.AwaitingEvidence != 0) {
			return nil, total, errFleetWaveState
		}
		sum.add(w.FleetOperationCountBuckets)
	}
	if sum != total {
		return nil, total, errFleetWaveState
	}
	return waves, total, nil
}

// Start opens zero in the START transaction. Promotion opens exactly the
// successor in the same transaction that drains its predecessor.
func openFleetWave(tx *gorm.DB, op *FleetOperation, no int32, now time.Time) error {
	if no == 0 {
		if op.ActiveWave.Valid {
			return errFleetWaveState
		}
		if _, _, err := fleetCheckedWaves(tx, op, true); err != nil {
			return err
		}
	}
	result := tx.Model(&FleetOperationWave{}).
		Where("operation_id = ? AND wave_no = ? AND opened_at IS NULL AND drained_at IS NULL", op.ID, no).
		Update("opened_at", now)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return errFleetWaveState
	}
	return nil
}

// advanceFleetWave runs only after finishDriven rechecks RUNNING and the
// observed epoch. fleetControl journals the decision and increments the epoch.
func advanceFleetWave(tx *gorm.DB, op *FleetOperation, now time.Time) (map[string]any, *FleetOperationEvent, error) {
	if !op.ActiveWave.Valid {
		return nil, nil, errFleetWaveState
	}
	waves, total, err := fleetCheckedWaves(tx, op, true)
	if err != nil {
		return nil, nil, err
	}
	current := waves[op.ActiveWave.Int32]
	next := current.WaveNo + 1
	last := int(next) == len(waves)
	// Nothing remains to hold back after the final posting decision. Its
	// outstanding evidence continues to settle independently of dispatch.
	if total.postingPending() {
		if reason := total.pauseReason(op); reason != "" {
			return map[string]any{"dispatch": FleetDispatchPaused, "pause_reason": reason},
				&FleetOperationEvent{Kind: fleetEventAutoPause, Reason: reason}, nil
		}
	}
	if current.postingPending() || (!last && current.AwaitingEvidence != 0) {
		return nil, nil, illegal(op, "advanced while wave work remains")
	}
	result := tx.Model(&FleetOperationWave{}).
		Where("operation_id = ? AND wave_no = ? AND drained_at IS NULL", op.ID, current.WaveNo).
		Update("drained_at", now)
	if result.Error != nil {
		return nil, nil, result.Error
	}
	if result.RowsAffected != 1 {
		return nil, nil, errFleetWaveState
	}
	if last {
		changes, event := fleetDispatchChanges(op, total.Posted, now)
		return changes, event, nil
	}
	if err := openFleetWave(tx, op, next, now); err != nil {
		return nil, nil, err
	}
	return map[string]any{"active_wave": next},
		&FleetOperationEvent{Kind: fleetEventWaveOpened, Reason: strconv.Itoa(int(next))}, nil
}
