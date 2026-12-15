// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/devicechain-io/dc-microservice/core"
)

func TestScanRotationGivesEveryQuestionTheFirstTurnInEachRound(t *testing.T) {
	var r scanRotation
	key := scanRotationKey{group: 0, tenant: "A", questions: "a\x1eb\x1ec"}
	var starts []int
	for range 6 {
		starts = append(starts, r.Next(key, 3))
	}
	require.Equal(t, []int{0, 1, 2, 0, 1, 2}, starts)
	require.Zero(t, r.Next(scanRotationKey{questions: "single"}, 1), "a single question has nowhere else to start")
}

func TestScanRotationKeepsEachShardTenantAndQuestionSetApart(t *testing.T) {
	var r scanRotation
	a0 := scanRotationKey{group: 0, tenant: "A", questions: "a\x1eb"}
	a1 := scanRotationKey{group: 1, tenant: "A", questions: "a\x1eb"}
	b0 := scanRotationKey{group: 0, tenant: "B", questions: "a\x1eb"}
	c0 := scanRotationKey{group: 0, tenant: "A", questions: "a\x1eb\x1ec"}
	require.Equal(t, 0, r.Next(a0, 2))
	// Visits to other shards, tenants and question sets do not move A's position on shard 0.
	for range 3 {
		r.Next(a1, 2)
		r.Next(b0, 2)
		r.Next(c0, 3)
		r.EndCycle(1)
	}
	require.Equal(t, 1, r.Next(a0, 2))
	require.Equal(t, 0, r.Next(a0, 2))
}

func TestScanRotationForgetsWhatACompletedCycleDidNotVisit(t *testing.T) {
	var r scanRotation
	visited := scanRotationKey{group: 0, tenant: "A", questions: "a\x1eb"}
	gone := scanRotationKey{group: 0, tenant: "B", questions: "a\x1eb"}
	otherShard := scanRotationKey{group: 1, tenant: "C", questions: "a\x1eb"}
	r.Next(visited, 2)
	r.Next(gone, 2)
	r.Next(otherShard, 2)
	r.EndCycle(0) // all three were visited in shard 0's cycle 0, or belong to shard 1
	require.Equal(t, 3, r.len())
	require.Equal(t, 1, r.Next(visited, 2))
	r.EndCycle(0) // B was not visited during cycle 1
	require.Equal(t, 2, r.len())
	require.Equal(t, 0, r.Next(gone, 2), "a forgotten position starts over")
	require.Equal(t, 1, r.Next(otherShard, 2), "another shard's cycle does not forget shard 1's positions")
}

// cancellingStallReader answers like heldClockReader, except that a question about the stalled
// point uses up the whole tick, as a device-management that keeps timing out does. It ends the
// tick at once rather than waiting out a real second.
type cancellingStallReader struct {
	heldClockReader
	stalled string
	endTick *context.CancelFunc
	asked   *[]string
}

func (r cancellingStallReader) ReadControlEvidence(ctx context.Context, devices []string, point string, effect ControlEffect) (ControlEvidenceAnswer, error) {
	*r.asked = append(*r.asked, point)
	if point == r.stalled {
		(*r.endTick)()
		return ControlEvidenceAnswer{}, context.DeadlineExceeded
	}
	return r.heldClockReader.ReadControlEvidence(ctx, devices, point, effect)
}

// stalledScan queues one setColor command and then n-1 setDim commands for tenant A, so in
// command-ID order setColor comes first, and every setDim question uses up its tick. It runs
// the scan for the given number of shard-0 ticks; withOtherShard runs a tick of a second
// shard between them, as StartDispatchEvidence does concurrently. For each visit to the first
// page, the only one that carries both questions, it reports whether setColor was asked.
func stalledScan(t *testing.T, n, ticks int, withOtherShard bool) []bool {
	t.Helper()
	api, _, _, clock, _, _ := heldDispatchFixture(t, 0)
	ctx := as(core.WithTenant(context.Background(), "A"), personClaims())
	for i := range n {
		name := "setDim"
		if i == 0 {
			name = "setColor"
		}
		_, err := api.CreateCommand(ctx, &CommandCreateRequest{Token: fmt.Sprintf("stall-%03d", i),
			DeviceToken: fmt.Sprintf("lamp-%03d", i), Name: name})
		require.NoError(t, err)
	}
	var asked []string
	var endTick context.CancelFunc
	api.ControlEvidence = cancellingStallReader{api.ControlEvidence.(heldClockReader), "setDim", &endTick, &asked}
	start := *clock
	var floorCursor string
	var cursor, otherCursor uint
	var colorAsked []bool
	for tick := range ticks {
		// Far enough apart that every stored verdict is due again: each visit asks DM afresh.
		*clock = start.Add(time.Duration(tick) * 2 * time.Hour)
		_, _, ok := api.syncControlFloors(context.Background(), 0, &floorCursor)
		require.True(t, ok)
		tickCtx, cancel := context.WithCancel(context.Background())
		endTick = cancel
		asked = asked[:0]
		firstPage := cursor == 0
		api.syncDispatchEvidence(tickCtx, 0, &cursor)
		cancel()
		if firstPage {
			require.Contains(t, asked, "setDim", "tick %d", tick)
			colorAsked = append(colorAsked, slices.Contains(asked, "setColor"))
		}
		if withOtherShard {
			api.syncDispatchEvidence(context.Background(), 1, &otherCursor)
		}
	}
	return colorAsked
}

// TestAStalledQuestionGetsNoMoreThanItsShareOfFirstTurns is the full-page case: with exactly
// one page of commands, the scan alternates a full page with the empty page that ends the
// cycle, so a rotation driven by a tick counter gave every visit the same starting question,
// and the question behind the stalled one was never asked. Each visit to the same questions now
// starts one later, however the ticks fall: around a page boundary, and with another shard
// ticking in between.
func TestAStalledQuestionGetsNoMoreThanItsShareOfFirstTurns(t *testing.T) {
	for _, n := range []int{dispatchFloorPage - 1, dispatchFloorPage, dispatchFloorPage + 1, 2 * dispatchFloorPage} {
		for _, otherShard := range []bool{false, true} {
			t.Run(fmt.Sprintf("%d commands, other shard %v", n, otherShard), func(t *testing.T) {
				colorAsked := stalledScan(t, n, 12, otherShard)
				// setDim stalls whenever it goes first, so setColor is asked on alternate visits.
				require.GreaterOrEqual(t, len(colorAsked), 4)
				for i := 1; i < len(colorAsked); i++ {
					require.NotEqual(t, colorAsked[i-1], colorAsked[i], "visits %d and %d both started with the same question: %v", i-1, i, colorAsked)
				}
			})
		}
	}
}
