// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// A lease that expires is closed by the first reader to see it, in the next generation,
// and a renewal judged against the expired pointer closes instead of reviving it.
func TestSnapshotLeaseExpiryClosesBeforeARenewal(t *testing.T) {
	var cell snapshotLeaseCell
	t0 := time.Unix(1_800_000_000, 0)
	opened := cell.publish(cell.current(t0), t0, t0.Add(10*time.Second))
	require.NotNil(t, opened)
	held := *opened

	// The renewer judged the lease live at t0+9s, then a reader crossed its expiry.
	judged := cell.current(t0.Add(9 * time.Second))
	require.Same(t, opened, judged)
	afterExpiry := t0.Add(11 * time.Second)
	closed := cell.current(afterExpiry)
	require.False(t, closed.open)
	require.Equal(t, held.gen+1, closed.gen)

	require.Nil(t, cell.publish(judged, afterExpiry, afterExpiry.Add(10*time.Second)), "a renewal from the expired pointer")
	require.False(t, cell.current(afterExpiry).open)
	require.False(t, cell.holds(held, afterExpiry))

	// A fresh opening is a new generation: the check taken under the first never holds.
	reopened := cell.publish(cell.current(afterExpiry), afterExpiry, afterExpiry.Add(10*time.Second))
	require.NotNil(t, reopened)
	require.NotEqual(t, held.gen, reopened.gen)
	require.False(t, cell.holds(held, afterExpiry))
	require.True(t, cell.holds(*reopened, afterExpiry))
}

// A renewal whose pointer changed under it (a close in between) closes rather than
// overwriting the close, and a renewal never extends a check taken before it.
func TestSnapshotLeaseRenewalOnlyFromTheUnchangedLivePointer(t *testing.T) {
	var cell snapshotLeaseCell
	t0 := time.Unix(1_800_000_000, 0)
	opened := cell.publish(cell.current(t0), t0, t0.Add(10*time.Second))
	held := *opened
	renewed := cell.publish(cell.current(t0.Add(5*time.Second)), t0.Add(5*time.Second), t0.Add(15*time.Second))
	require.NotNil(t, renewed)
	require.Equal(t, held.gen, renewed.gen, "a renewal keeps the generation")
	require.True(t, cell.holds(held, t0.Add(9*time.Second)))
	require.False(t, cell.holds(held, t0.Add(12*time.Second)), "but never the earlier check's own deadline")
	require.True(t, cell.holds(*renewed, t0.Add(12*time.Second)))

	judged := cell.current(t0.Add(6 * time.Second))
	cell.close()
	require.Nil(t, cell.publish(judged, t0.Add(6*time.Second), t0.Add(20*time.Second)))
	require.False(t, cell.current(t0.Add(6*time.Second)).open)
	require.False(t, cell.holds(*renewed, t0.Add(6*time.Second)))
}

// A renewer that judged the lease live but publishes after its deadline, with no reader
// in between to close it, closes instead of extending the expired lease.
func TestSnapshotLeaseLateRenewalCloses(t *testing.T) {
	var cell snapshotLeaseCell
	t0 := time.Unix(1_800_000_000, 0)
	opened := cell.publish(cell.current(t0), t0, t0.Add(10*time.Second))
	judged := cell.current(t0.Add(9 * time.Second))
	late := t0.Add(11 * time.Second)
	require.Nil(t, cell.publish(judged, late, late.Add(10*time.Second)))
	require.False(t, cell.holds(*opened, late))
	cur := cell.current(late)
	require.False(t, cur.open)
	require.NotEqual(t, opened.gen, cur.gen)
}

func censusRoute(t *testing.T, api *Api) (*snapshotScaleCensus, *scaleClock) {
	t.Helper()
	c, clock := newScaleCensus()
	api.fleetSnapshots, api.snapshotScale = nil, c
	settle(t, c, clock, []SnapshotScalePod{scalePod("self")})
	return c, clock
}

// The census route guards the snapshot copy exactly as the ledger route does: a census
// withdrawn and reopened inside the copy's transaction rolls the copy back.
func TestSnapshotScaleRouteGuardsTheCopy(t *testing.T) {
	f := newSnapshotCopyFixture(t, 2)
	c, clock := censusRoute(t, f.api)
	_, err := f.api.planSnapshot(f.ctx, f.api.snapshotActivated, f.snap.ID, f.req, "creator", nil,
		fleetSnapshotPlanHooks{beforeCommit: func(tx *gorm.DB) error {
			_, ok := tx.Statement.Context.Deadline()
			require.True(t, ok, "the copy is bounded by the census lease")
			c.withdraw()
			settle(t, c, clock, []SnapshotScalePod{scalePod("self")})
			return nil
		}})
	require.ErrorIs(t, err, errSnapshotInactive)
	require.Empty(t, f.lines(f.op()))

	_, err = f.api.planSnapshot(f.ctx, f.api.snapshotActivated, f.snap.ID, f.req, "creator", nil, fleetSnapshotPlanHooks{})
	require.NoError(t, err, "the control: an undisturbed census copies")
	require.NotEmpty(t, f.lines(f.op()))
}

// Start and resume run under the census lease on the census route, with no ledger
// participant installed at all.
func TestSnapshotScaleRouteControlsResume(t *testing.T) {
	e := snapshotPostFixture(t, false, FleetConfigSetIntent{Key: "k", Unset: true})
	c, clock := censusRoute(t, e.api)
	_, err := e.api.PauseFleetOperation(e.ctx, e.op.Token, alice.Name)
	require.NoError(t, err)
	c.withdraw()
	_, err = e.api.ResumeFleetOperation(e.ctx, e.op.Token, e.op.ContractDigest, nil, alice)
	requireFleetCode(t, err, FleetCodeNewerThanServer) // a closed census, as a closed ledger lease
	settle(t, c, clock, []SnapshotScalePod{scalePod("self")})
	resumed, err := e.api.ResumeFleetOperation(e.ctx, e.op.Token, e.op.ContractDigest, nil, alice)
	require.NoError(t, err)
	require.Equal(t, FleetDispatchRunning, resumed.Dispatch)
}

// The pacing rule is sampled once per pass and pinned: a census that closes after the
// sample makes the pass charge and post nothing more, it never re-reads the rule per call.
func TestSnapshotScalePassPinsItsPacingRule(t *testing.T) {
	e := driveFixture(t, 3, FleetSafetyRequest{})
	scaleDriver(t, e)
	c, clock := censusRoute(t, e.api)
	mode := e.api.fleetScaleMode()
	require.True(t, mode.on)
	c.withdraw()
	settle(t, c, clock, []SnapshotScalePod{scalePod("self")}) // reopened: a per-call resample would say yes
	require.True(t, e.api.FleetScalePacing())
	_, err := e.api.acquireFleetPermits(e.ctx, e.op.ID, fleetTargetKindDeviceList, 3, 50, time.Time{}, FleetCaps{50, 500}, mode)
	require.ErrorIs(t, err, errFleetScaleModeChanged)
	got, err := e.api.acquireFleetPermits(e.ctx, e.op.ID, fleetTargetKindDeviceList, 3, 50, time.Time{}, FleetCaps{50, 500}, e.api.fleetScaleMode())
	require.NoError(t, err)
	require.Positive(t, got, "the control: a rule sampled under the open lease charges")

	// Through the pass: withdrawn as the permits are taken, it posts nothing.
	fleetPermitHook = func(time.Time, int) { c.withdraw() }
	t.Cleanup(func() { fleetPermitHook = nil })
	res := e.drive(t)
	require.Zero(t, res.Posted)
	require.Equal(t, FleetHoldRateLimit, res.Hold)
	require.EqualValues(t, 3, e.count(t, FleetPostingPlanned))
}
