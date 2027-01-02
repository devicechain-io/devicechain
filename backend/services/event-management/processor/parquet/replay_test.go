// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package parquet

import (
	"testing"

	"github.com/devicechain-io/dc-event-management/model"
	"github.com/stretchr/testify/require"
)

// Retention removed a row while the history was still being read.
func TestReplayPageChanged(t *testing.T) {
	x, rows := receiptFixture(t)
	saveReceipt(t, x, 1, rows[:1], "file")
	replay := model.ParquetReplay{Source: [32]byte{1}, After: model.PartCursor{Ordinal: 9, RunID: "z"}, Matches: []byte{0, 0, 0}}
	left, err := x.filterPage(rows[:2], model.ChunkRange{}, nil, &replay, false)
	require.NoError(t, err)
	require.Len(t, left, 1)
	require.Len(t, replay.Skipped, 1)
}
