// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/stretchr/testify/require"
)

type postingPods struct {
	self string
	uids []string
}

func (p postingPods) ConvergedPods() (string, []string, bool) {
	return p.self, p.uids, p.uids != nil
}

func TestFleetPartitionedDueSQL(t *testing.T) {
	db, queries := postgresProbeSQL(t)
	op := &FleetOperation{ID: 123, TargetKind: fleetTargetKindSnapshot, ActiveWave: sql.NullInt32{Valid: true}}
	_, err := fleetDueLinesInRange(db, op, fleetScaleBatch, &fleetOrdinalBounds{66666, 100000})
	require.NoError(t, err)
	require.NotEmpty(t, *queries)
	query := (*queries)[len(*queries)-1]
	arms := strings.Split(query, " UNION ALL ")
	require.Len(t, arms, 2)
	for _, arm := range arms {
		require.Contains(t, arm, "wave_no = ")
		require.Contains(t, arm, fleetPlannedPredicate)
		require.Contains(t, arm, "ordinal > ")
		require.Contains(t, arm, "ordinal <= ")
		require.NotContains(t, arm, "FOR UPDATE")
	}
	require.Contains(t, query, "(SELECT clock_timestamp())")
	require.Equal(t, 3, strings.Count(query, `"fleet_operation_lines"."tenant_id" =`))
	require.Equal(t, 3, strings.Count(query, "LIMIT "))
}

func TestFleetOrdinalRangePartition(t *testing.T) {
	pods := []string{"e", "a", "c", "b", "d"}
	for n := 1; n <= len(pods); n++ {
		uids := pods[:n]
		sorted := slices.Sorted(slices.Values(uids))
		for _, targets := range []int32{1, 2, 5, 17, 99_999, 100_000} {
			var previous int32
			for i, self := range sorted {
				rank, ok := fleetReplicaRank(self, uids)
				require.True(t, ok)
				require.Equal(t, i, rank)
				b := fleetOrdinalRange(targets, rank, n)
				require.Equal(t, previous, b.lo)
				require.Equal(t, targets*int32(i+1)/int32(n), b.hi)
				previous = b.hi
			}
			require.Equal(t, targets, previous)
		}
	}
	require.Equal(t, []string{"e", "a", "c", "b", "d"}, pods)
}

func TestFleetSelectionStealsAfterExhaustion(t *testing.T) {
	f := newSnapshotCopyFixture(t, 10)
	op, err := f.plan(fleetSnapshotPlanHooks{})
	require.NoError(t, err)
	op.ActiveWave.Valid = true
	api := f.api
	api.fleetDriver.scale = true
	api.fleetDriver.inventory = postingPods{"b", []string{"e", "c", "a", "b", "d"}}
	check := func(want ...int32) {
		t.Helper()
		due, err := api.selectFleetDueLines(f.db, op, fleetScaleBatch, api.fleetScaleMode())
		require.NoError(t, err)
		var got []int32
		for _, line := range due {
			got = append(got, line.Ordinal)
		}
		require.Equal(t, want, got)
	}
	lines := f.lines(op)
	deferLine := func(i int, delay time.Duration) {
		t.Helper()
		require.NoError(t, f.db.Model(&lines[i-1]).Update("next_attempt_at", time.Now().Add(delay)).Error)
	}
	deferLine(1, -time.Hour)
	deferLine(3, -time.Hour)
	check(3, 4) // merge local retries and first attempts, ignoring earlier foreign work
	deferLine(4, time.Hour)
	check(3)
	deferLine(3, time.Hour)
	check(5, 6)
	check(7, 8)
	for i := 5; i <= 9; i++ {
		deferLine(i, time.Hour)
	}
	check(10)
	check(1, 2)
	check() // both foreign probes (c and d) exhausted, e must wait
	check(10)
	// Pod e has gone away. The old view still reaches it by stealing.
	// After convergence d must leave ordinal 7 to c and own 10 directly.
	deferLine(7, -time.Hour)
	api.fleetDriver.inventory = postingPods{"d", []string{"a", "b", "c", "d", "e"}}
	check(7)
	api.fleetDriver.inventory = postingPods{"d", []string{"a", "b", "c", "d"}}
	check(10)
	deferLine(7, time.Hour)
	api.fleetDriver.inventory = postingPods{"a", []string{"a"}}
	check(1, 2, 10)
	api.fleetDriver.inventory = nil
	check(1, 2, 10)
}

// Membership only schedules work. A view selection cannot use (none, self missing,
// an empty or duplicate UID) reads the whole active wave exactly as before.
func TestFleetSelectionFallsBackToTheWholeWave(t *testing.T) {
	f := newSnapshotCopyFixture(t, 10)
	op, err := f.plan(fleetSnapshotPlanHooks{})
	require.NoError(t, err)
	op.ActiveWave.Valid = true
	api := f.api
	api.fleetDriver.scale = true
	ordinals := func(lines []FleetOperationLine) (got []int32) {
		for _, line := range lines {
			got = append(got, line.Ordinal)
		}
		return got
	}
	whole, err := fleetDueLines(f.db, op, fleetScaleBatch)
	require.NoError(t, err)
	require.Len(t, whole, 10)
	for _, uids := range [][]string{nil, {}, {"b"}, {"a", ""}, {"a", "a"}, {"a", "b", "b"}} {
		api.fleetDriver.inventory = postingPods{"a", uids}
		due, err := api.selectFleetDueLines(f.db, op, fleetScaleBatch, api.fleetScaleMode())
		require.NoError(t, err)
		require.Equal(t, ordinals(whole), ordinals(due), "%v", uids)
	}
	// The control: a usable view narrows the read to this replica's own range.
	api.fleetDriver.inventory = postingPods{"a", []string{"a", "b"}}
	due, err := api.selectFleetDueLines(f.db, op, fleetScaleBatch, api.fleetScaleMode())
	require.NoError(t, err)
	require.Equal(t, []int32{1, 2, 3, 4, 5}, ordinals(due))
}

// The production path: an opted-in replica's own census membership reaches the
// driver's selection, with nothing installed by hand, and leaves with the lease.
func TestFleetSelectionFollowsTheCensus(t *testing.T) {
	e := snapshotPostFixture(t, false, FleetConfigSetIntent{Key: "k", Unset: true})
	require.NoError(t, schema.NewFleetScalePacingSchema().Migrate(e.api.RDB.Database))
	e.api.PrincipalStanding = &fakeStanding{answer: map[string]bool{alice.Name: true}}
	// Pod a lists two writer containers; both are validated, then folded into one UID.
	pods := []SnapshotScalePod{scalePod("b"), scalePod("a"), scalePod("a"), {UID: "gone", Finished: true}}
	e.api.EnableSnapshotScalePreview("a", func(context.Context) ([]SnapshotScalePod, error) { return pods, nil })
	clock := &scaleClock{now: time.Now().Truncate(time.Second)}
	e.api.snapshotScale.now = func() time.Time { return clock.now }
	for {
		require.NoError(t, e.api.RunSnapshotScaleCensus(e.ctx))
		if e.api.snapshotScale.activated() {
			break
		}
		clock.advance(SnapshotScaleCensusPeriod)
	}
	require.Nil(t, e.api.fleetDriver.inventory)
	mode := e.api.fleetScaleMode()
	require.True(t, mode.on)
	require.NotNil(t, mode.pods)
	self, uids, ok := mode.pods.ConvergedPods()
	require.True(t, ok)
	require.Equal(t, "a", self)
	require.Equal(t, []string{"a", "b"}, uids)

	// Rank 0 of two owns no ordinal of a one-target snapshot, so the driver's pass
	// reaches the line only by probing b's range, which leaves a steal cursor.
	result, err := e.api.DriveFleetOperation(e.ctx, e.op.Token, DefaultFleetCaps)
	require.NoError(t, err)
	require.Equal(t, 1, result.Posted)
	require.Contains(t, e.api.fleetDriver.steals, fleetStealKey{e.op.TenantId, e.op.ID},
		"the driver selected without the census membership")

	// A dirty census closes the lease and takes its membership with it.
	pods = append(pods, SnapshotScalePod{UID: "c", Image: scaleImage, ImageID: scaleDigest})
	require.NoError(t, e.api.RunSnapshotScaleCensus(e.ctx))
	mode = e.api.fleetScaleMode()
	require.False(t, mode.on)
	require.Nil(t, mode.pods)
}

// Membership belongs to the generation of the lease it was read under.
func TestSnapshotScaleMembershipFollowsTheLease(t *testing.T) {
	c, clock := newScaleCensus()
	settle(t, c, clock, []SnapshotScalePod{scalePod("self"), scalePod("peer")})
	l, ok := c.snapshotLease()
	require.True(t, ok)
	_, uids, _ := c.postingMembers(l).ConvergedPods()
	require.Equal(t, []string{"peer", "self"}, uids)
	// A renewal in the same generation publishes the newer membership.
	clock.advance(SnapshotScaleCensusPeriod)
	census(c, clock, []SnapshotScalePod{scalePod("self")}, nil)
	_, uids, _ = c.postingMembers(l).ConvergedPods()
	require.Equal(t, []string{"self"}, uids)
	// A UID-less writer leaves the lease open but publishes no membership.
	clock.advance(SnapshotScaleCensusPeriod)
	census(c, clock, []SnapshotScalePod{scalePod("self"), scalePod("")}, nil)
	require.True(t, c.activated())
	require.Nil(t, c.postingMembers(l))
	// Closing forgets it, and a reopened generation never revives the old one.
	clock.advance(SnapshotScaleCensusPeriod)
	census(c, clock, []SnapshotScalePod{scalePod("self")}, nil)
	require.NotNil(t, c.postingMembers(l))
	c.withdraw()
	require.Nil(t, c.postingMembers(l))
	settle(t, c, clock, []SnapshotScalePod{scalePod("self")})
	require.Nil(t, c.postingMembers(l))
	reopened, _ := c.snapshotLease()
	require.NotNil(t, c.postingMembers(reopened))
}

// A full cursor map makes room for a new operation, never by dropping the entry
// being updated, so a busy operation keeps rotating through every foreign range.
func TestFleetStealCursorSurvivesAFullMap(t *testing.T) {
	var s fleetDriverState
	view := fleetStealCursor{wave: 0, rank: 0, replicas: 5}
	busy := fleetStealKey{"t", 1}
	require.Zero(t, s.stealOffset(busy, view, 2))
	for i := range fleetStealCursors {
		s.stealOffset(fleetStealKey{"t", uint(100 + i)}, view, 1)
	}
	require.Len(t, s.steals, fleetStealCursors)
	for want := 2; want < 10; want += 2 {
		require.Equal(t, want%4, s.stealOffset(busy, view, 0))
		s.stealOffset(busy, view, 2)
		require.Len(t, s.steals, fleetStealCursors)
	}
	// A new view (another wave, rank or width) restarts the rotation.
	require.Zero(t, s.stealOffset(busy, fleetStealCursor{wave: 1, rank: 0, replicas: 5}, 0))
}

// Freeze both hints before any post. These inconsistent inventories each
// place self last, so both own ordinal one of the one-target snapshot.
func stalePostingReplica(t *testing.T, e *postEnv) *Api {
	t.Helper()
	other := NewApi(e.api.RDB)
	activateSnapshotFixture(t, other)
	e.api.fleetDriver.inventory = postingPods{"c", []string{"a", "b", "c"}}
	other.fleetDriver.inventory = postingPods{"b", []string{"a", "b"}}
	for _, api := range []*Api{e.api, other} {
		api.fleetDriver.scale = true
		due, err := api.selectFleetDueLines(api.RDB.DB(e.ctx), e.op, fleetScaleBatch, api.fleetScaleMode())
		require.NoError(t, err)
		require.Len(t, due, 1)
		require.Equal(t, e.line.ID, due[0].ID)
	}
	return other
}

func TestFleetStaleSelectionCannotDoublePost(t *testing.T) {
	e := snapshotPostFixture(t, false, FleetConfigSetIntent{Key: "k", Unset: true})
	other := stalePostingReplica(t, e)
	legacy, err := fleetDueLines(e.api.RDB.DB(e.ctx), e.op, fleetScaleBatch)
	require.NoError(t, err)
	require.Len(t, legacy, 1)
	require.Equal(t, e.line.ID, legacy[0].ID)

	// Lose the final CAS after writing the effect. Accepting a zero-row
	// update would commit a revision for a line that was never claimed.
	cancelFromInside(e, "claim")
	t.Cleanup(func() { fleetPostHook = nil })
	require.Equal(t, FleetPostLostRace, e.post(t).Outcome)
	fleetPostHook = nil
	assertNoSnapshotEffect(t, e)
	require.Equal(t, FleetPostingPlanned, e.reload(t).Posting)

	result, err := other.PostFleetLine(e.ctx, e.op.ID, e.line.ID, e.lease)
	require.NoError(t, err)
	require.Equal(t, FleetPosted, result.Outcome)
	e.api.fleetDriver.scale = false
	result, err = e.api.PostFleetLine(e.ctx, e.op.ID, legacy[0].ID, e.lease)
	require.NoError(t, err)
	require.Equal(t, FleetPostLostRace, result.Outcome)
	require.EqualValues(t, 1, countRevisions(t, e.api, e.ctx))
	require.Equal(t, FleetPostingPosted, e.reload(t).Posting)
}
