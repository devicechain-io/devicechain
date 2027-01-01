// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"github.com/rs/zerolog/log"

	"github.com/devicechain-io/dc-event-processing/internal/averages"
	"github.com/devicechain-io/dc-event-processing/model"
	"github.com/devicechain-io/dc-microservice/messaging"
)

// restoreAverages rebuilds the time window averages saved beside the engine.
//
// The column may hold less than the engine beside it: a pod that predates the column moves the
// row on without it (the saved position then differs), and saved bytes may not be readable. The
// windows are then started again and their averages held back until they are whole. Detection on
// the readings themselves goes on, so neither stops the partition. The loop is left dirty, so the
// first checkpoint replaces what was discarded, a purged tenant's readings included.
func (rp *ResolvedEventsProcessor) restoreAverages(snap *model.DetectSnapshot) *averages.Set {
	if snap.Averages == nil { // no pod that knows the column has written this row
		return averages.New(averages.DefaultLimits, false)
	}
	set, err := averages.Restore(averages.DefaultLimits, snap.Averages, uint64(snap.StreamSeq))
	if err != nil {
		log.Warn().Err(err).Str("partition", rp.partitionID()).
			Msg("Starting the time window averages again: no average is given until its window has filled with new readings.")
		rp.dirty = true
		return averages.New(averages.DefaultLimits, true)
	}
	return set
}

// loseEvicted returns a check to make after each read of reader: messages that retention removed
// before they were applied took readings with them. A message that a tenant purge removed from
// between others did not.
func (rp *ResolvedEventsProcessor) loseEvicted(reader messaging.ReplayReader) func() {
	stats, ok := reader.(messaging.RangeStatser)
	if !ok {
		return func() {}
	}
	var seen uint64
	return func() {
		if evicted := stats.RangeStats().Evicted; evicted > seen {
			seen = evicted
			rp.averages.Lose()
		}
	}
}

// emptySnapshot is the row of an engine that has applied nothing.
func (rp *ResolvedEventsProcessor) emptySnapshot() (*model.DetectSnapshot, error) {
	payload, err := rp.snapshotEngine()
	if err != nil {
		return nil, err
	}
	floors, err := rp.storedFallFloors()
	if err != nil {
		return nil, err
	}
	averaged, err := rp.averages.Snapshot(0)
	return &model.DetectSnapshot{PartitionId: rp.partitionID(), Watermark: rp.engine.Watermark(),
		Payload: payload, FallFloors: floors, Averages: averaged}, err
}
