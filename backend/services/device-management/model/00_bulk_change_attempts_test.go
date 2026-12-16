// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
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
		due, err := api.selectFleetDueLines(f.db, op, fleetScaleBatch)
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

func TestFleetSelectionRequiresConvergence(t *testing.T) {
	e := snapshotPostFixture(t, false, FleetConfigSetIntent{Key: "k", Unset: true})
	require.NoError(t, schema.NewFleetScalePacingSchema().Migrate(e.api.RDB.Database))
	e.api.fleetDriver.scale = true
	e.api.PrincipalStanding = &fakeStanding{answer: map[string]bool{alice.Name: true}}
	for _, uids := range [][]string{nil, {}, {"b"}, {"a", ""}, {"a", "a"}, {"a", "b", "b"}} {
		e.api.fleetDriver.inventory = postingPods{"a", uids}
		result, err := e.api.DriveFleetOperation(e.ctx, e.op.Token, DefaultFleetCaps)
		require.NoError(t, err)
		require.Equal(t, FleetHoldNotActivated, result.Hold)
	}
	rt, err := e.api.FleetOperationRuntimeOf(e.ctx, e.op)
	require.NoError(t, err)
	require.Zero(t, rt.PaceIssued)
	assertNoSnapshotEffect(t, e)
	// A mathematically empty local range can still steal from the last rank.
	e.api.fleetDriver.inventory = postingPods{"a", []string{"a", "b", "c"}}
	result, err := e.api.DriveFleetOperation(e.ctx, e.op.Token, DefaultFleetCaps)
	require.NoError(t, err)
	require.Equal(t, 1, result.Posted)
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
		due, err := api.selectFleetDueLines(api.RDB.DB(e.ctx), e.op, fleetScaleBatch)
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
