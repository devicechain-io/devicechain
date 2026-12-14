// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"slices"

	"github.com/devicechain-io/dc-microservice/ledger/waves"
	"gorm.io/gorm"
)

// Assign needs the ordered unique tokens, not the full identity rows. Only
// explicit cohorts pay for this projection, once per invocation outside the
// admission and operation locks. Replay derives it from the same frozen set.
type fleetSnapshotCopy struct {
	fleetSnapshotPlanRequest
	byToken map[string]int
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
	return tx.Create(&rows).Error
}

func (p *fleetSnapshotCopy) attribute(op *FleetOperation, members []fleetSnapshotPlanMember) error {
	if !op.PlanningSpec.Valid {
		return nil
	}
	for i, m := range members {
		wave, ok := p.byToken[m.Token]
		if !ok && p.Patch != nil && len(p.Patch.Waves) > 0 {
			return fleetErr(FleetCodeSnapshotIncomplete, "frozen wave assignment is missing")
		}
		no := int32(wave) // No explicit cohorts means one implicit wave zero.
		members[i].Wave = &no
	}
	return nil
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
	if !slices.Equal(actual, sizes) {
		return errFleetSnapshotReviewChanged
	}
	return nil
}
