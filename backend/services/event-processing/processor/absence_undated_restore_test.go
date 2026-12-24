// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	detectcore "github.com/devicechain-io/dc-event-processing/internal/detect/core"
	"github.com/devicechain-io/dc-event-processing/internal/runtime"
	"github.com/stretchr/testify/require"
)

// The service restores a checkpoint that holds nothing about an armed absence's reading (one
// written before readings were held) as a detection with no date, never as one dated by when
// it fires.
func TestRestoreLeavesAnUnheldAbsenceUndated(t *testing.T) {
	id := runtime.ComposeRuleID("acme", "p1@v1/r1")
	rp, eng := armedProcessor(t, id)
	key := detectcore.SeriesKey{Rule: id, Series: "dev1"}
	eng.ProcessReceived(1, testBase, detectcore.Receipt{Received: testBase, Stored: testBase},
		[]detectcore.Event{{Seq: 1, Key: key, Time: testBase}})
	rp.dirty = true
	require.True(t, rp.forceCheckpoint(context.Background()))

	snap, ok, err := rp.Store.Load(context.Background(), rp.partitionID())
	require.NoError(t, err)
	require.True(t, ok)
	var sections map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(snap.Payload, &sections))
	require.Contains(t, sections, "absUnits", "setup: this build holds the reading")
	delete(sections, "absUnits")
	older, err := json.Marshal(sections)
	require.NoError(t, err)
	// Only the payload changes; the checkpoint's position stays.
	snap.Payload = older
	require.NoError(t, rp.Store.Save(context.Background(), snap))

	require.NoError(t, rp.restore(context.Background()))
	rp.engine.Advance(testBase.Add(time.Hour))
	got := rp.engine.Drain()
	require.Len(t, got, 1)
	require.True(t, got[0].Armed)
	require.True(t, got[0].ArmedAt.IsZero())
}
