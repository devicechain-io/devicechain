// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"testing"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
)

// The enqueue's evidence read asks device-management to let it queue briefly for a reader slot; the
// request that ends in the dispatch refresh path never carries that mark.
func TestEnqueueEvidenceReadAsksToWaitForASlot(t *testing.T) {
	api := newTestApi(t)
	var asked, waits int
	api.ControlEvidence = readerFunc(func(ctx context.Context, _ []string) (ControlEvidenceAnswer, error) {
		asked++
		if core.EvidenceWaitFromContext(ctx) {
			waits++
		}
		return ControlEvidenceAnswer{}, nil
	})
	ctx := as(core.WithTenant(context.Background(), "A"), personClaims())
	_, err := api.CreateCommand(ctx, &CommandCreateRequest{Token: "cmd-wait", DeviceToken: "dev-1", Name: "reboot"})
	require.NoError(t, err)
	require.Positive(t, asked, "the enqueue never read evidence")
	require.Equal(t, asked, waits, "an enqueue-time read did not ask to wait")
}

// markWatcher answers like the held reader and counts the reads that carried the wait mark.
type markWatcher struct {
	heldClockReader
	marked *int
}

func (r markWatcher) ReadControlEvidence(ctx context.Context, devices []string, point string, effect ControlEffect) (ControlEvidenceAnswer, error) {
	if core.EvidenceWaitFromContext(ctx) {
		*r.marked++
	}
	return r.heldClockReader.ReadControlEvidence(ctx, devices, point, effect)
}

// A due refresh driven through the real dispatch worker must read evidence without the wait mark: it has a
// tick to keep and may not queue for a slot.
func TestDispatchRefreshReadsEvidenceWithoutTheWaitMark(t *testing.T) {
	api, _, _, clock, latency, reads := heldDispatchFixture(t, 1)
	marked := 0
	api.ControlEvidence = markWatcher{heldClockReader: heldClockReader{clock: clock, latency: latency, reads: reads}, marked: &marked}
	var floorCursor controlFloorScan
	var cursor dispatchScan
	_, _, ok := api.syncControlFloors(context.Background(), 0, &floorCursor)
	require.True(t, ok)
	api.syncDispatchEvidence(context.Background(), 0, &cursor)
	require.Positive(t, *reads, "the worker never read evidence, so the test proves nothing")
	require.Zero(t, marked, "a dispatch refresh asked to wait for a reader slot")
}
