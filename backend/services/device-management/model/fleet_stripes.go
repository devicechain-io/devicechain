// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"cmp"
	"maps"
	"slices"

	"github.com/devicechain-io/dc-microservice/rdb"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// A selector exists only for format 1. Missing rows are legacy, including
// all predecessor reservations. A failed lookup must abort the decision.
func fleetStriped(tx *gorm.DB, op *FleetOperation) (bool, error) {
	if !fleetSnapshotV2(op) {
		return false, nil
	}
	var n int64
	err := tx.Model(&FleetOperationFormat{}).Where("operation_id = ?", op.ID).Count(&n).Error
	return n == 1, err
}

// The format fixes both the width and the mapping from immutable line IDs.
const (
	fleetAccountingLegacy  = 0
	fleetAccountingStriped = 1
	fleetStripeCount       = 16
)

// Only the first fresh copy may allocate. All subsequent writes require the
// exact rows to exist. This transaction holds the exclusive operation fence
// and inserts only fresh lines after generation, stripes and wave metadata.
func createFleetStripes(tx *gorm.DB, op *FleetOperation, waves int) error {
	if !fleetSnapshotV2(op) || waves < 1 || waves > 20 {
		return errFleetWaveState
	}
	id := int64(op.ID)
	if err := tx.Create(&FleetOperationCounter{TenantId: op.TenantId, OperationId: id}).Error; err != nil {
		return err
	}
	rows := make([]FleetOperationStripe, 0, fleetStripeCount*(waves+1))
	for stripe := range fleetStripeCount {
		for wave := -1; wave < waves; wave++ {
			rows = append(rows, FleetOperationStripe{
				TenantId: op.TenantId, OperationId: id, Stripe: int16(stripe), WaveNo: int32(wave),
			})
		}
	}
	// At most 336 rows with 15 columns, well below the bind limit.
	result := tx.Create(&rows)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != int64(len(rows)) {
		return errFleetWaveState
	}
	return nil
}

func (sum *FleetOperationCountBuckets) add(w FleetOperationCountBuckets) {
	sum.Planned += w.Planned
	sum.Posted += w.Posted
	sum.Refused += w.Refused
	sum.Skipped += w.Skipped
	sum.Cancelled += w.Cancelled
	sum.Dispatching += w.Dispatching
	sum.PostingUnknown += w.PostingUnknown
	sum.PostTimeRefusals += w.PostTimeRefusals
	sum.AwaitingEvidence += w.AwaitingEvidence
	sum.Failures += w.Failures
	sum.Ambiguities += w.Ambiguities
}

// A fenced decision locks physical rows, never a GROUP BY result. The PK
// order is also the trigger order. Reading one extra row detects extra waves.
func fleetStripeRows(tx *gorm.DB, opID uint, lock bool) *gorm.DB {
	q := tx.Where("operation_id = ?", opID).Order("stripe, wave_no")
	if lock {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	return q
}

// Fold operation and wave totals independently. Even a missing empty stripe
// is corruption. The legacy buckets on wave metadata are never a fallback.
func fleetFoldStripes(tx *gorm.DB, op *FleetOperation, waves []FleetOperationWave, lock bool) (FleetOperationCountBuckets, error) {
	var total FleetOperationCountBuckets
	if !fleetSnapshotV2(op) || len(waves) == 0 || len(waves) > 20 {
		return total, errFleetWaveState
	}
	width := len(waves) + 1
	var rows []FleetOperationStripe
	if err := fleetStripeRows(tx, op.ID, lock).Limit(fleetStripeCount*width + 1).Find(&rows).Error; err != nil {
		return total, err
	}
	if len(rows) != fleetStripeCount*width {
		return total, errFleetWaveState
	}
	for i := range waves {
		waves[i].FleetOperationCountBuckets = FleetOperationCountBuckets{}
	}
	for i, row := range rows {
		wave := i%width - 1
		if row.Stripe != int16(i/width) || row.WaveNo != int32(wave) {
			return total, errFleetWaveState
		}
		if wave == -1 {
			total.add(row.FleetOperationCountBuckets)
		} else {
			waves[wave].add(row.FleetOperationCountBuckets)
		}
	}
	return total, nil
}

// Settlement pages are bounded by fleetSettlementBatch. Build the union
// from the rows that survived the line lock wait. No per-line CAS (and no
// contradiction INSERT) may precede this pass. Headers are immutable and
// a line that moved to another operation cannot pass its original CAS.
func fleetLockSettlementCounts(tx *gorm.DB, headers map[int64]*fleetSettlementRow, lines []FleetOperationLine) error {
	type key struct {
		stripe int16
		wave   int32
	}
	groups := make(map[int64]map[key]bool)
	for _, line := range lines {
		id := line.OperationId
		header := headers[id]
		if header == nil || header.DriverProtocol != 2 {
			continue
		}
		if groups[id] == nil {
			groups[id] = make(map[key]bool)
		}
		switch header.AccountingFormat {
		case fleetAccountingLegacy:
		case fleetAccountingStriped:
			if !line.WaveNo.Valid || line.WaveNo.Int32 < 0 || line.WaveNo.Int32 >= 20 {
				return errFleetWaveState
			}
			stripe := int16(line.ID % fleetStripeCount)
			groups[id][key{stripe, -1}] = true
			groups[id][key{stripe, line.WaveNo.Int32}] = true
		default:
			return errFleetWaveState
		}
	}
	for _, id := range slices.Sorted(maps.Keys(groups)) {
		if headers[id].AccountingFormat == fleetAccountingLegacy {
			if err := fleetLockLegacyAccounting(tx, id, headers[id].TargetKind == fleetTargetKindSnapshot); err != nil {
				return err
			}
			continue
		}
		// At most fleetStripeCount x 21 pairs, so one chunk in practice. Chunks
		// follow the (stripe, wave_no) order the lock query uses, so the lock
		// order stays global across chunks.
		sorted := slices.SortedFunc(maps.Keys(groups[id]), func(a, b key) int {
			return cmp.Or(cmp.Compare(a.stripe, b.stripe), cmp.Compare(a.wave, b.wave))
		})
		for chunk := range slices.Chunk(sorted, rdb.MaxLookupKeys) {
			keys := make([][]any, 0, len(chunk))
			for _, k := range chunk {
				keys = append(keys, []any{k.stripe, k.wave})
			}
			var rows []FleetOperationStripe
			err := fleetStripeRows(tx, uint(id), true).Select("stripe", "wave_no").
				Where("(stripe, wave_no) IN ?", keys).Find(&rows).Error
			if err != nil {
				return err
			}
			if len(rows) != len(keys) {
				return errFleetWaveState
			}
		}
	}
	return nil
}

func fleetLockLegacyAccounting(tx *gorm.DB, id int64, waves bool) error {
	lock := clause.Locking{Strength: "UPDATE"}
	var counter FleetOperationCounter
	if err := tx.Clauses(lock).Where("operation_id = ?", id).Take(&counter).Error; err != nil {
		return err
	}
	if waves {
		var rows []FleetOperationWave
		return tx.Clauses(lock).Where("operation_id = ?", id).Order("wave_no").Find(&rows).Error
	}
	return nil
}
