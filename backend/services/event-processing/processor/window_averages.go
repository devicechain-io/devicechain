// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"github.com/rs/zerolog/log"

	"github.com/devicechain-io/dc-event-processing/internal/averages"
	"github.com/devicechain-io/dc-event-processing/model"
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
