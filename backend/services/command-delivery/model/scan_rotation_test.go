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

func (r *scanRotation) len() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	var count int
	for _, pages := range r.tenants {
		count += len(pages.last)
	}
	return count
}

func TestScanRotationGivesEveryQuestionTheFirstTurnInEachRound(t *testing.T) {
	var r scanRotation
	var starts []int
	for range 6 {
		starts = append(starts, r.Next(0, "A", []string{"a", "b", "c"}))
		r.EndCycle(0)
	}
	require.Equal(t, []int{0, 1, 2, 0, 1, 2}, starts)
}

func TestScanRotationFollowsTheLastNameAcrossPageChanges(t *testing.T) {
	var r scanRotation
	require.Zero(t, r.Next(0, "A", []string{"c"}))
	require.Zero(t, r.Next(0, "A", []string{"a", "b"}))
	r.EndCycle(0)
	require.Equal(t, 2, r.Next(0, "A", []string{"a", "b", "d"}), "continue after the missing c")
	require.Equal(t, 1, r.Next(0, "A", []string{"a", "b"}), "the second page follows its own a")
	r.EndCycle(0)
	require.Zero(t, r.Next(0, "A", []string{"a", "b"}), "wrap after d")
	r.EndCycle(0)
	require.Equal(t, 1, r.len(), "the second page disappeared")
}

func TestScanRotationForgetsOnlyAbsentPagesOfTheCompletedShard(t *testing.T) {
	var r scanRotation
	names := []string{"a", "b"}
	r.Next(0, "A", names)
	r.Next(0, "B", names)
	r.Next(1, "A", names)
	r.EndCycle(0)
	require.Equal(t, 3, r.len())
	require.Equal(t, 1, r.Next(0, "A", names))
	r.EndCycle(0)
	require.Equal(t, 2, r.len())
	require.Zero(t, r.Next(0, "B", names), "a forgotten page starts over")
	r.EndCycle(1)
	require.Equal(t, 1, r.Next(1, "A", names), "shard 0 did not reset shard 1")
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
	scan := evidenceScanTick(t, api, clock, "setDim")
	var cursor, otherCursor dispatchScan
	var colorAsked []bool
	for tick := range ticks {
		firstPage := cursor.after == 0
		asked := scan(&cursor)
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

// evidenceScanTick advances far enough between ticks that every verdict is due again.
func evidenceScanTick(t *testing.T, api *Api, clock *time.Time, stalled string) func(*dispatchScan) []string {
	t.Helper()
	var asked []string
	var endTick context.CancelFunc
	api.ControlEvidence = cancellingStallReader{api.ControlEvidence.(heldClockReader), stalled, &endTick, &asked}
	var floorCursor controlFloorScan
	return func(cursor *dispatchScan) []string {
		t.Helper()
		_, _, ok := api.syncControlFloors(context.Background(), 0, &floorCursor)
		require.True(t, ok)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		endTick = cancel
		asked = nil
		api.syncDispatchEvidence(ctx, 0, cursor)
		*clock = clock.Add(2 * time.Hour)
		return asked
	}
}

func TestDispatchScanRotatesIdenticalPagesIndependently(t *testing.T) {
	api, commands, _, clock, _, _ := heldDispatchFixture(t, 2*dispatchFloorPage)
	db := api.RDB.DB(core.WithTenant(context.Background(), "A"))
	colors := []*Command{commands[0], commands[dispatchFloorPage]}
	for _, cmd := range colors {
		require.NoError(t, db.Model(cmd).Update("name", "setColor").Error)
	}
	scan := evidenceScanTick(t, api, clock, "setDim")
	var cursor dispatchScan
	for cycle, first := range []string{"setColor", "setDim", "setColor"} {
		for page, cmd := range colors {
			at := *clock
			asked := scan(&cursor)
			require.NotEmpty(t, asked)
			require.Equal(t, first, asked[0], "cycle %d page %d", cycle, page)
			if first == "setColor" {
				var v commandControlVerdict
				require.NoError(t, db.Where("command_id = ?", cmd.ID).Take(&v).Error)
				require.Equal(t, cmd.DeviceToken, v.Device)
				require.True(t, at.Equal(v.ReadAt), "stale evidence for %s", cmd.DeviceToken)
			}
		}
		require.Empty(t, scan(&cursor)) // Empty page after the two full pages.
		require.Zero(t, cursor)
	}
}

func TestDispatchScanRotatesThroughChangingQuestions(t *testing.T) {
	api, commands, _, clock, _, _ := heldDispatchFixture(t, 3)
	db := api.RDB.DB(core.WithTenant(context.Background(), "A"))
	require.NoError(t, db.Model(commands[1]).Update("name", "setFan").Error)
	scan := evidenceScanTick(t, api, clock, "setDim")
	var cursor dispatchScan
	var starts []string
	for _, name := range []string{"setX", "setY", "setX", "setY"} {
		require.NoError(t, db.Model(commands[2]).Update("name", name).Error)
		asked := scan(&cursor)
		require.Zero(t, cursor)
		require.NotEmpty(t, asked)
		starts = append(starts, asked[0])
	}
	require.Equal(t, []string{"setDim", "setFan", "setX", "setY"}, starts)
}

func TestDispatchScanRotatesInCanonicalOrder(t *testing.T) {
	api, commands, _, clock, _, _ := heldDispatchFixture(t, 3)
	db := api.RDB.DB(core.WithTenant(context.Background(), "A"))
	scan := evidenceScanTick(t, api, clock, "")
	var cursor dispatchScan
	names := []string{"setColor", "setDim", "setFan"}
	for _, first := range []string{"setColor", "setDim", "setFan"} {
		for i, name := range names {
			require.NoError(t, db.Model(commands[i]).Update("name", name).Error)
		}
		asked := scan(&cursor)
		require.Zero(t, cursor)
		require.Len(t, asked, 3)
		require.Equal(t, first, asked[0])
		slices.Reverse(names)
	}
}

func TestDispatchScanForgetsAbsentTenant(t *testing.T) {
	api, commands, _, clock, _, _ := heldDispatchFixture(t, 2)
	db := api.RDB.DB(core.WithTenant(context.Background(), "A"))
	require.NoError(t, db.Model(commands[0]).Update("name", "setColor").Error)
	scan := evidenceScanTick(t, api, clock, "")
	var cursor dispatchScan
	require.Len(t, scan(&cursor), 2)
	require.Equal(t, 1, api.dispatchScanRotation.len())
	require.NoError(t, db.Where("tenant_id = ?", "A").Delete(&Command{}).Error)
	require.Empty(t, scan(&cursor))
	require.Zero(t, cursor)
	require.Zero(t, api.dispatchScanRotation.len())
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
