// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devicechain-io/dc-microservice/control"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/devicechain-io/dc-microservice/controljournal"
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

// A turn the tick cut short is served again from the same question and the same page occurrence.
func TestScanRotationUndoServesTheSameQuestionAgain(t *testing.T) {
	var r scanRotation
	names := []string{"a", "b", "c"}
	require.Equal(t, 0, r.Next(0, "A", names))
	r.EndCycle(0)
	r.Begin(0, "A")
	require.Equal(t, 1, r.Next(0, "A", names))
	r.Undo(0, "A")
	r.Undo(0, "A") // Once only.
	require.Equal(t, 1, r.Next(0, "A", names))
	r.EndCycle(0)
	require.Equal(t, 2, r.Next(0, "A", names))
	// A turn that asked nothing has nothing to take back.
	r.Begin(0, "A")
	r.Undo(0, "A")
	require.Equal(t, 0, r.Next(0, "A", names)) // Same cycle, a second page occurrence.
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
		// A first turn the tick cut short is served again on the next tick, so a
		// visit to a page is up to two ticks; the second starts with the same question.
		for {
			ctx, cancel := context.WithCancel(context.Background())
			endTick = cancel
			asked = nil
			api.syncDispatchEvidence(ctx, 0, cursor)
			cancel()
			*clock = clock.Add(2 * time.Hour)
			if !cursor.cut {
				return asked
			}
		}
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
			asked := scan(&cursor)
			at := clock.Add(-2 * time.Hour) // The clock of the last tick of the visit.
			require.NotEmpty(t, asked)
			require.Equal(t, first, asked[0], "cycle %d page %d", cycle, page)
			if first == "setColor" {
				var v commandControlVerdict
				require.NoError(t, db.Where("command_id = ?", cmd.ID).Take(&v).Error)
				require.Equal(t, cmd.DeviceToken, v.Device)
				require.True(t, at.Equal(v.ReadAt), "stale evidence for %s", cmd.DeviceToken)
			}
		}
		// The last ID ends the sweep even on an exactly full page.
		requireSweepEnded(t, cursor)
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
		requireSweepEnded(t, cursor)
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
		requireSweepEnded(t, cursor)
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
	requireSweepEnded(t, cursor)
	require.Zero(t, api.dispatchScanRotation.len())
}

// TestAStalledQuestionGetsNoMoreThanItsShareOfFirstTurns is the full-page case: with exactly
// one page of commands, the old scan alternated a full page with an empty page, so a
// rotation driven by a tick counter gave every visit the same starting question,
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

func TestShadowStallResumesInsidePage(t *testing.T) {
	api, _, _, clock, _, _ := heldDispatchFixture(t, 1)
	healthy := scaleCommands(t, api, "B", dispatchFloorPage-1, CommandQueued)
	var floors controlFloorScan
	_, _, ok := api.syncControlFloors(t.Context(), 0, &floors)
	require.True(t, ok)
	var scan dispatchScan
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var asked []string
	api.ControlEvidence = cancellingStallReader{api.ControlEvidence.(heldClockReader), "setDim", &cancel, &asked}
	api.syncDispatchEvidence(ctx, 0, &scan)
	require.Equal(t, []string{"setDim"}, asked)
	require.Zero(t, scan.after, "the unvisited tenant must remain on this page")
	api.syncDispatchEvidence(t.Context(), 0, &scan)
	var v commandControlVerdict
	require.NoError(t, api.RDB.DB(core.WithTenant(t.Context(), "B")).Where("command_id = ?", healthy[0].ID).Take(&v).Error)
	require.True(t, clock.Equal(v.ReadAt))
}

// endsTickOnQuestion cancels the tick at its first n questions, as a read that uses up the pass.
type endsTickOnQuestion struct {
	heldClockReader
	cancel *context.CancelFunc
	left   *int
}

func (r endsTickOnQuestion) ReadControlEvidence(ctx context.Context, devices []string, point string, effect ControlEffect) (ControlEvidenceAnswer, error) {
	if *r.left > 0 {
		*r.left--
		(*r.cancel)()
		return ControlEvidenceAnswer{}, context.DeadlineExceeded
	}
	return r.heldClockReader.ReadControlEvidence(ctx, devices, point, effect)
}

func cutFirstTurns(t *testing.T, cuts int) (*Api, *dispatchScan, func() int64) {
	api, _, _, _, _, _ := heldDispatchFixture(t, 1)
	_, _, ok := api.syncControlFloors(t.Context(), 0, &controlFloorScan{})
	require.True(t, ok)
	scan := &dispatchScan{}
	left := cuts
	var cancel context.CancelFunc
	api.ControlEvidence = endsTickOnQuestion{api.ControlEvidence.(heldClockReader), &cancel, &left}
	tick := func() {
		var ctx context.Context
		ctx, cancel = context.WithCancel(t.Context())
		defer cancel()
		api.syncDispatchEvidence(ctx, 0, scan)
	}
	tick()
	stored := func() int64 {
		var n int64
		require.NoError(t, api.RDB.DB(core.WithTenant(t.Context(), "A")).Model(&commandControlVerdict{}).Where("command_id < 1000").Count(&n).Error)
		return n
	}
	require.Zero(t, stored(), "a cut turn stores nothing")
	require.NotNil(t, scan.page, "the cut first turn stays on its page")
	require.Zero(t, scan.next)
	tick()
	return api, scan, stored
}

// The first turn of a tick that discovery used up is served on the next tick.
func TestShadowFirstTurnCutOnceIsServedOnRetry(t *testing.T) {
	_, scan, stored := cutFirstTurns(t, 1)
	require.EqualValues(t, 1, stored())
	require.Nil(t, scan.page)
	require.False(t, scan.cut)
}

// A second cut moves the scan on, so a tenant that is always slow cannot hold it up.
func TestShadowFirstTurnCutTwiceMovesOn(t *testing.T) {
	_, scan, stored := cutFirstTurns(t, 2)
	require.Zero(t, stored())
	require.Nil(t, scan.page, "the scan moved on past the tenant")
	require.False(t, scan.cut)
	require.Zero(t, scan.upper, "the sweep of this single page ended")
}

func TestStaleVerdictsDrainDuringFullShadowPage(t *testing.T) {
	api, _, _, clock, _, _ := heldDispatchFixture(t, dispatchFloorPage+1)
	api.dispatchCleanup = time.Minute // A cancelled statement would drop the in-memory test database.
	db := api.RDB.DB(core.WithTenant(t.Context(), "A"))
	for i := range 2*dispatchFloorPage + 1 {
		require.NoError(t, db.Create(&commandControlVerdict{TenantId: "A", Token: fmt.Sprintf("gone-%d", i), CommandId: uint(1000 + i),
			RefreshAfter: clock.Add(-time.Hour)}).Error)
	}
	api.ControlEvidence = slowHeldReader{api.ControlEvidence.(heldClockReader)}
	_, _, ok := api.syncControlFloors(t.Context(), 0, &controlFloorScan{})
	require.True(t, ok)
	var cursor dispatchScan
	api.syncDispatchEvidence(t.Context(), 0, &cursor)
	require.NotZero(t, cursor.after, "the scan stopped after a full page")
	var left int64
	require.NoError(t, db.Model(&commandControlVerdict{}).Where("command_id >= 1000").Count(&left).Error)
	require.Zero(t, left)
}

func TestShadowDiscoveryKeepsFullTick(t *testing.T) {
	api, _, _, _, _, reads := heldDispatchFixture(t, 1)
	_, _, ok := api.syncControlFloors(t.Context(), 0, &controlFloorScan{})
	require.True(t, ok)
	callbacks := api.RDB.Database.Callback().Query()
	const hook = "test:slow_discovery"
	require.NoError(t, callbacks.Before("gorm:query").Register(hook, func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*[]controljournal.DispatchCommandLocator); ok {
			time.Sleep(970 * time.Millisecond)
		}
		if tx.Statement.Table == "command_control_verdicts" && core.IsSystemContext(tx.Statement.Context) {
			<-tx.Statement.Context.Done() // Cleanup consumes its entire allowance.
		}
	}))
	defer callbacks.Remove(hook)
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		api.syncDispatchEvidence(t.Context(), 0, &dispatchScan{})
		require.Equal(t, 1, *reads, "970ms discovery must still reach the evidence reader")
		require.Equal(t, dispatchFloorInterval, time.Since(start))
	})
}

func TestShadowWrapsUnderContinuousArrivals(t *testing.T) {
	for _, n := range []int{1, 2} {
		t.Run(fmt.Sprintf("%d replicas", n), func(t *testing.T) {
			first, _, _, clock, _, _ := heldDispatchFixture(t, 0)
			behind := scaleCommands(t, first, "behind", 1, CommandCancelled)[0]
			scaleCommands(t, first, "busy", 2*dispatchFloorPage, CommandQueued)
			_, _, ok := first.syncControlFloors(t.Context(), 0, &controlFloorScan{})
			require.True(t, ok)
			replicas := []*Api{first}
			if n == 2 {
				peer := NewApi(first.RDB)
				scaleJournal(t, peer)
				peer.dispatchNow = first.dispatchNow
				peer.ControlEvidence = first.ControlEvidence
				replicas = append(replicas, peer)
			}
			scans := make([]dispatchScan, n)
			for _, api := range replicas {
				api.ControlEvidence = slowHeldReader{api.ControlEvidence.(heldClockReader)}
				api.dispatchScanRotation.Next(0, "gone", []string{"old"})
				api.dispatchScanRotation.EndCycle(0)
			}
			db := first.RDB.DB(core.WithTenant(t.Context(), "behind"))
			// One page per tick per replica. Even the combined scan rate
			// cannot catch the new arrivals by chasing the live end.
			for tick := range 3 {
				for i, api := range replicas {
					// Let the peer's stored verdicts lapse so each replica
					// actually spends its page budget on the same backlog.
					*clock = clock.Add(3 * time.Second)
					api.syncDispatchEvidence(t.Context(), 0, &scans[i])
					if tick == 0 {
						require.Greater(t, scans[i].after, behind.ID)
					}
				}
				if tick == 0 {
					require.NoError(t, db.Model(&behind).Update("status", CommandQueued.String()).Error)
				}
				scaleCommands(t, first, fmt.Sprintf("arrival-%d", tick), n*dispatchFloorPage, CommandQueued)
				_, _, ok = first.syncControlFloors(t.Context(), 0, &controlFloorScan{})
				require.True(t, ok)
			}
			var verdict commandControlVerdict
			require.NoError(t, db.Where("command_id = ?", behind.ID).Take(&verdict).Error)
			for i, api := range replicas {
				require.Contains(t, api.dispatchScanRotation.tenants, scanTenant{0, "behind"}, "replica %d", i)
				require.NotContains(t, api.dispatchScanRotation.tenants, scanTenant{0, "gone"}, "replica %d", i)
			}
		})
	}
}

func TestShadowDiscoveryIsolatesFailedRangeAndRetries(t *testing.T) {
	api, _, _, _, _, _ := heldDispatchFixture(t, 0)
	bad := scaleCommands(t, api, "bad", 1, CommandQueued)[0]
	good := scaleCommands(t, api, "good", 1, CommandQueued)[0]
	_, _, ok := api.syncControlFloors(t.Context(), 0, &controlFloorScan{})
	require.True(t, ok)
	callbacks := api.RDB.Database.Callback().Query()
	const hook = "test:bad_range"
	var failures int
	require.NoError(t, callbacks.After("gorm:query").Register(hook, func(tx *gorm.DB) {
		page, ok := tx.Statement.Dest.(*[]controljournal.DispatchCommandLocator)
		if ok && len(*page) > 0 && (*page)[0].ID == bad.ID {
			failures++
			tx.AddError(context.DeadlineExceeded)
		}
	}))
	var scan dispatchScan
	for range 6 {
		api.syncDispatchEvidence(t.Context(), 0, &scan)
	}
	require.NoError(t, callbacks.Remove(hook))
	require.GreaterOrEqual(t, failures, 2)
	var verdicts []commandControlVerdict
	db := api.RDB.DB(core.WithSystemContext(t.Context()))
	require.NoError(t, db.Find(&verdicts).Error)
	require.Len(t, verdicts, 1, "only the healthy range should have been served")
	require.Equal(t, good.ID, verdicts[0].CommandId)
	for range 2 {
		api.syncDispatchEvidence(t.Context(), 0, &scan)
	}
	require.NoError(t, db.Where("command_id = ?", bad.ID).Take(&commandControlVerdict{}).Error,
		"the next sweep must revisit the failed range")
}

// Reproduce a tenant yielding no rows after discovery, even if the
// locator statement had found the whole page available.
func TestExpiryPassesUnproductiveTenant(t *testing.T) {
	api, _, _, clock, _, _ := heldDispatchFixture(t, 0)
	for i := range dispatchFloorPage + 1 {
		tenant := "head"
		if i == dispatchFloorPage {
			tenant = "tail"
		}
		db := api.RDB.DB(core.WithTenant(t.Context(), tenant))
		require.NoError(t, db.Create(&commandControlVerdict{TenantId: tenant, CommandId: uint(i + 1), Token: fmt.Sprintf("old-%d", i),
			RefreshAfter: clock.Add(-time.Hour + time.Duration(i)*time.Second)}).Error)
	}
	db := api.RDB.DB(core.WithSystemContext(t.Context()))
	require.NoError(t, db.Exec(`CREATE TRIGGER busy BEFORE DELETE ON command_control_verdicts
		WHEN OLD.tenant_id = 'head' BEGIN SELECT RAISE(IGNORE); END`).Error)
	api.expireDispatchVerdicts(t.Context(), 0, *clock)
	var left int64
	require.NoError(t, db.Model(&commandControlVerdict{}).Where("tenant_id = 'tail'").Count(&left).Error)
	require.Zero(t, left)
}

// requireSweepEnded is that nothing of the sweep's position remains. An enforcing
// build also keeps its own empty bookkeeping in the cursor.
func requireSweepEnded(t *testing.T, cursor dispatchScan) {
	t.Helper()
	if control.Enforced {
		require.Empty(t, cursor.questions.at)
		cursor.questions, cursor.verdicts = failedTurns{}, controljournal.DispatchVerdictCursor{}
	}
	require.Zero(t, cursor)
}
