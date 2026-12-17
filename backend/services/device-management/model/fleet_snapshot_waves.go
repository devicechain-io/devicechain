// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"maps"
	"slices"
	"strings"

	"github.com/devicechain-io/dc-microservice/ledger/waves"
	"gorm.io/gorm"
)

// Assign needs the ordered unique tokens, not the full identity rows. Only
// explicit cohorts pay for this projection, once per invocation outside the
// admission and operation locks. Replay derives it from the same frozen set.
type fleetSnapshotCopy struct {
	fleetSnapshotPlanRequest
	byToken map[string]int
	tokens  []string
}

func (p *fleetSnapshotCopy) needsAssignment() bool {
	return p.Patch != nil && len(p.Patch.Waves) > 0 && p.byToken == nil
}

func (p *fleetSnapshotCopy) assign(db *gorm.DB, count int32) error {
	if count <= 0 || count > fleetSnapshotPlanCap {
		return fleetErr(FleetCodeSnapshotIncomplete, "invalid snapshot size")
	}
	tokens := make([]string, 0, count)
	for len(tokens) < int(count) {
		var page []string
		n := min(fleetSnapshotPlanChunk, int(count)-len(tokens))
		if err := db.Model(&FleetTargetSnapshotMember{}).
			Where("snapshot_id = ? AND ordinal > ?", p.SnapshotID, len(tokens)).
			Order("ordinal").Limit(n).Pluck("device_token", &page).Error; err != nil {
			return err
		}
		if len(page) != n {
			return fleetErr(FleetCodeSnapshotIncomplete, "missing frozen tokens")
		}
		tokens = append(tokens, page...)
	}
	assigned, err := waves.Assign(p.Patch.cohorts(), tokens)
	if err != nil {
		return fleetErr(FleetCodeInvalidRequest, "invalid snapshot waves: %v", err)
	}
	if len(assigned) != len(tokens) {
		return fleetErr(FleetCodeSnapshotIncomplete, "snapshot tokens are not unique")
	}
	p.byToken = assigned
	p.tokens = tokens
	return nil
}

func (p *fleetSnapshotCopy) sizes(op *FleetOperation) []int32 {
	if !op.PlanningSpec.Valid {
		return nil // Original 32-member frames contain no wave field.
	}
	if p.byToken == nil {
		return []int32{op.TargetCount}
	}
	sizes := make([]int32, len(p.Patch.Waves))
	for _, wave := range p.byToken {
		sizes[wave]++
	}
	return sizes
}

func (p *fleetSnapshotCopy) createWaves(tx *gorm.DB, op *FleetOperation) error {
	var rows []FleetOperationWave
	for i, n := range p.sizes(op) {
		rows = append(rows, FleetOperationWave{TenantId: op.TenantId, OperationId: int64(op.ID), WaveNo: int32(i), FrozenSize: n})
	}
	striped, err := fleetStriped(tx, op)
	if err != nil {
		return err
	}
	if striped {
		if err := createFleetStripes(tx, op, len(rows)); err != nil {
			return err
		}
	}
	return tx.Create(&rows).Error
}

func (p *fleetSnapshotCopy) attribute(op *FleetOperation, members []fleetSnapshotPlanMember) error {
	if !op.PlanningSpec.Valid {
		return nil
	}
	for i, m := range members {
		wave, ok := p.byToken[m.Token]
		// Percentage cohorts depend on order. Check the original projection
		// on both copy and verification, including corrections before the
		// first verification transaction arms the generation.
		if p.Patch != nil && len(p.Patch.Waves) > 0 && (!ok || m.Ordinal <= 0 ||
			int(m.Ordinal) > len(p.tokens) || p.tokens[m.Ordinal-1] != m.Token) {
			return fleetErr(FleetCodeSnapshotIncomplete, "frozen wave assignment changed")
		}
		no := int32(wave) // No explicit cohorts means one implicit wave zero.
		members[i].Wave = &no
	}
	return nil
}

// The predecessor wrote planning_spec but no wave headers. New copies
// create their headers atomically with the first range. Upgrade an old
// prefix in place, preserving erasures and the original identity digest.
// During conversion the runtime checkpoint carries both hash chains,
// separated by "|" (absent in a normal verification digest).
func (p *fleetSnapshotCopy) upgradeWavePage(tx *gorm.DB, op *FleetOperation, runtime *FleetOperationRuntime) (bool, error) {
	end := op.PlanningCopied.Int32
	if !op.PlanningSpec.Valid || end == 0 {
		return false, nil
	}
	striped, err := fleetStriped(tx, op)
	if err != nil {
		return false, err
	}
	if striped {
		// A resumed striped prefix must already own the entire rectangle.
		return false, fleetCheckSnapshotWaves(tx, op, p.sizes(op))
	}
	after := runtime.VerifiedCursor.Int32
	old, next, converting := strings.Cut(runtime.VerifiedDigest.String, "|")
	if !converting {
		if runtime.VerifiedCursor.Valid || runtime.VerifiedDigest.Valid {
			return false, nil
		}
		var count int64
		if err := tx.Model(&FleetOperationWave{}).Where("operation_id = ? AND wave_no = 0", op.ID).Count(&count).Error; err != nil || count != 0 {
			return false, err
		}
		old, next = op.RequestDigest, op.RequestDigest
	} else if !runtime.VerifiedCursor.Valid || after <= 0 || after >= end || after%fleetSnapshotPlanChunk != 0 {
		return false, fleetErr(FleetCodeSnapshotIncomplete, "invalid wave conversion checkpoint")
	}
	n := min(end-after, fleetSnapshotPlanChunk)
	members, err := fleetSnapshotPlanMembers(tx, p.SnapshotID, after, n, int(n))
	if err != nil {
		return false, err
	}
	old, err = fleetSnapshotPlanContribution(op, old, members)
	if err != nil {
		return false, err
	}
	if err := p.attribute(op, members); err != nil {
		return false, err
	}
	next, err = fleetSnapshotPlanContribution(op, next, members)
	if err != nil {
		return false, err
	}
	// Lock in erasure order before the first update takes a counter lock.
	var ids []uint
	if err := tx.Model(&FleetOperationLine{}).Where("operation_id = ? AND ordinal > ? AND ordinal <= ? AND wave_no IS NULL",
		op.ID, after, after+n).Scopes(fleetLineLockOrder).Limit(int(n)).Pluck("id", &ids).Error; err != nil {
		return false, err
	}
	if len(ids) != int(n) {
		return false, fleetErr(FleetCodeSnapshotIncomplete, "invalid wave-free copy")
	}
	if !converting {
		if err := p.createWaves(tx, op); err != nil {
			return false, err
		}
	}
	groups := make(map[int32][]int32)
	for _, m := range members {
		groups[*m.Wave] = append(groups[*m.Wave], m.Ordinal)
	}
	for _, wave := range slices.Sorted(maps.Keys(groups)) {
		ordinals := groups[wave]
		if err := tx.Model(&FleetOperationLine{}).Where("operation_id = ? AND ordinal IN ?", op.ID, ordinals).
			Update("wave_no", wave).Error; err != nil {
			return false, err
		}
	}
	if after+n < end {
		return true, tx.Model(runtime).Updates(map[string]any{"verified_cursor": after + n, "verified_digest": old + "|" + next}).Error
	}
	if old != op.PlanningDigest.String {
		return false, fleetErr(FleetCodeSnapshotIncomplete, "legacy snapshot digest changed")
	}
	if err := tx.Model(runtime).Updates(map[string]any{"verified_cursor": nil, "verified_digest": nil}).Error; err != nil {
		return false, err
	}
	return true, fleetUpdateSnapshotPlan(tx, op.ID, map[string]any{"planning_digest": next})
}

func fleetCheckSnapshotWaves(tx *gorm.DB, op *FleetOperation, sizes []int32) error {
	var rows []FleetOperationWave
	if err := tx.Where("operation_id = ?", op.ID).Order("wave_no").Limit(21).Find(&rows).Error; err != nil {
		return err
	}
	var actual []int32
	for i, row := range rows {
		if row.WaveNo != int32(i) || row.FrozenSize <= 0 || row.OpenedAt.Valid || row.DrainedAt.Valid {
			return errFleetSnapshotReviewChanged
		}
		actual = append(actual, row.FrozenSize)
	}
	striped, err := fleetStriped(tx, op)
	if err != nil {
		return err
	}
	if striped {
		if _, err := fleetFoldStripes(tx, op, rows, false); err != nil {
			return err
		}
	}
	if !slices.Equal(actual, sizes) {
		return errFleetSnapshotReviewChanged
	}
	return nil
}
