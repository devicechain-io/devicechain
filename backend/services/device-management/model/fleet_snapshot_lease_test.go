// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"database/sql"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus/testutil"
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
	require.Equal(t, FleetHoldNotActivated, res.Hold)
	require.EqualValues(t, 3, e.count(t, FleetPostingPlanned))
}

// A close and reopen BEFORE the first lease's deadline still fails the first check: the
// generation, not only the deadline, binds it.
func TestSnapshotLeaseReopeningBeforeTheDeadlineIsANewGeneration(t *testing.T) {
	var cell snapshotLeaseCell
	t0 := time.Unix(1_800_000_000, 0)
	held := *cell.publish(cell.current(t0), t0, t0.Add(10*time.Second))
	cell.close()
	at := t0.Add(2 * time.Second)
	reopened := cell.publish(cell.current(at), at, at.Add(10*time.Second))
	require.NotNil(t, reopened)
	require.False(t, cell.holds(held, t0.Add(3*time.Second)), "inside the old deadline, a newer generation")
	require.True(t, cell.holds(*reopened, t0.Add(3*time.Second)))
}

// A census whose goroutine stalls between judging the lease live and publishing the
// renewal reads the clock again, and does not renew a lease that lapsed meanwhile.
func TestSnapshotScaleCensusRereadsTheClockBeforeRenewing(t *testing.T) {
	c, clock := newScaleCensus()
	clean := []SnapshotScalePod{scalePod("self")}
	settle(t, c, clock, clean)
	opened := clock.now // the lease runs to opened+10s
	reads := 0
	c.now = func() time.Time {
		reads++
		if reads == 1 {
			return opened.Add(9500 * time.Millisecond)
		}
		return opened.Add(10500 * time.Millisecond)
	}
	c.observe(opened.Add(9*time.Second), clean, nil)
	c.now = func() time.Time { return opened.Add(10500 * time.Millisecond) }
	require.False(t, c.activated(), "renewed from a stale clock reading")
}

func onFirst(t *testing.T, db *gorm.DB, kind, name string, match func(*gorm.DB) bool, do func()) {
	t.Helper()
	fired := false
	cb := func(tx *gorm.DB) {
		if !fired && match(tx) {
			fired = true
			do()
		}
	}
	var err error
	switch kind {
	case "create":
		err = db.Callback().Create().Before("gorm:create").Register(name, cb)
	case "update":
		err = db.Callback().Update().Before("gorm:update").Register(name, cb)
	case "query":
		err = db.Callback().Query().Before("gorm:query").Register(name, cb)
	}
	require.NoError(t, err)
	t.Cleanup(func() {
		switch kind {
		case "create":
			_ = db.Callback().Create().Remove(name)
		case "update":
			_ = db.Callback().Update().Remove(name)
		case "query":
			_ = db.Callback().Query().Remove(name)
		}
	})
	t.Cleanup(func() { require.True(t, fired, "%s never fired", name) })
}

func tableIs(table string) func(*gorm.DB) bool {
	return func(tx *gorm.DB) bool { return tx.Statement.Table == table }
}

// The census route guards the reservation: a census withdrawn and reopened at the
// header INSERT leaves no header and no runtime row.
func TestSnapshotScaleRouteGuardsTheReservation(t *testing.T) {
	armed(t)
	f := newSnapshotCopyFixture(t, 2)
	c, clock := censusRoute(t, f.api)
	onFirst(t, f.db, "create", "test:withdraw-reservation", tableIs("fleet_operations"), func() {
		c.withdraw()
		settle(t, c, clock, []SnapshotScalePod{scalePod("self")})
	})
	_, err := f.api.CreateFleetSnapshotOperation(f.ctx, &f.snap.Token, f.req, nil, nil, "creator")
	require.ErrorIs(t, err, errSnapshotInactive)
	require.Nil(t, f.op())
	var runtime int64
	require.NoError(t, f.db.Model(&FleetOperationRuntime{}).Count(&runtime).Error)
	require.Zero(t, runtime)
	_, err = f.api.CreateFleetSnapshotOperation(f.ctx, &f.snap.Token, f.req, nil, nil, "creator")
	require.NoError(t, err, "the control: an undisturbed census reserves")
}

// Resume's commit is bound to the lease it began under: withdrawn and reopened while
// its transaction writes, it rolls back even though activation is open again.
func TestSnapshotScaleRouteBindsTheResumeCommit(t *testing.T) {
	e := snapshotPostFixture(t, false, FleetConfigSetIntent{Key: "k", Unset: true})
	c, clock := censusRoute(t, e.api)
	_, err := e.api.PauseFleetOperation(e.ctx, e.op.Token, alice.Name)
	require.NoError(t, err)
	onFirst(t, e.api.RDB.DB(e.ctx), "update", "test:withdraw-resume", tableIs("fleet_operations"), func() {
		c.withdraw()
		settle(t, c, clock, []SnapshotScalePod{scalePod("self")})
	})
	_, err = e.api.ResumeFleetOperation(e.ctx, e.op.Token, e.op.ContractDigest, nil, alice)
	require.ErrorIs(t, err, errSnapshotInactive)
	got, err := e.api.fleetOperationByToken(e.ctx, e.op.Token)
	require.NoError(t, err)
	require.Equal(t, FleetDispatchPaused, got.Dispatch)
}

// The driver passes the mode it sampled at the start of the pass: a census withdrawn and
// reopened after that sample charges and posts nothing, where a resample would post.
func TestSnapshotScaleDriverDoesNotResampleMidPass(t *testing.T) {
	e := driveFixture(t, 3, FleetSafetyRequest{})
	scaleDriver(t, e)
	c, clock := censusRoute(t, e.api)
	onFirst(t, e.api.RDB.DB(e.ctx), "query", "test:withdraw-mid-pass", tableIs("fleet_operation_lines"), func() {
		c.withdraw()
		settle(t, c, clock, []SnapshotScalePod{scalePod("self")})
	})
	res := e.drive(t)
	require.Zero(t, res.Posted)
	require.Equal(t, FleetHoldNotActivated, res.Hold)
	require.EqualValues(t, 3, e.count(t, FleetPostingPlanned))
	var rt FleetOperationRuntime
	require.NoError(t, e.api.RDB.DB(e.ctx).Where("operation_id = ?", e.op.ID).First(&rt).Error)
	require.Zero(t, rt.PaceIssued, "the permits are charged under the pass's own rule, never a resample")
}

// The permit transaction checks the rule again before it commits, so a withdrawal while
// it writes charges nothing.
func TestSnapshotScalePermitChargeRechecksBeforeCommit(t *testing.T) {
	e := driveFixture(t, 3, FleetSafetyRequest{})
	scaleDriver(t, e)
	c, _ := censusRoute(t, e.api)
	mode := e.api.fleetScaleMode()
	onFirst(t, e.api.RDB.DB(e.ctx), "update", "test:withdraw-permit", tableIs("fleet_operation_runtime"), c.withdraw)
	_, err := e.api.acquireFleetPermits(e.ctx, e.op.ID, fleetTargetKindDeviceList, 3, 50, time.Time{}, FleetCaps{50, 500}, mode)
	require.ErrorIs(t, err, errFleetScaleModeChanged)
	var rt FleetOperationRuntime
	require.NoError(t, e.api.RDB.DB(e.ctx).Where("operation_id = ?", e.op.ID).First(&rt).Error)
	require.Zero(t, rt.PaceIssued, "nothing charged")
}

// A withdrawn pass keeps an undecided dependency's POST_ERROR hold and stores it, so the
// auto-pause clock starts and is not restarted by a census that comes and goes.
func TestSnapshotScaleWithdrawalKeepsTheDependencyHold(t *testing.T) {
	e := driveFixture(t, 3, FleetSafetyRequest{})
	scaleDriver(t, e)
	c, _ := censusRoute(t, e.api)
	db := e.api.RDB.DB(e.ctx)
	var line FleetOperationLine
	require.NoError(t, db.Where("operation_id = ?", e.op.ID).Order("ordinal").First(&line).Error)
	require.NoError(t, db.Model(&line).Updates(map[string]any{"attempts": 1, "last_error_code": FleetHoldPostError,
		"next_attempt_at": sql.NullTime{Time: time.Now().Add(time.Hour), Valid: true}}).Error)
	onFirst(t, db, "update", "test:withdraw-dependency", tableIs("fleet_operation_runtime"), c.withdraw)
	res := e.drive(t)
	require.Zero(t, res.Posted)
	require.Equal(t, FleetHoldPostError, res.Hold)
	var rt FleetOperationRuntime
	require.NoError(t, db.Where("operation_id = ?", e.op.ID).First(&rt).Error)
	require.Equal(t, FleetHoldPostError, rt.HoldCode, "a hold read from the lines is stored, withdrawn or not")
	require.True(t, rt.HoldSince.Valid, "the dependency clock starts on the withdrawn pass")
}

// A hold decided before a peer finished the operation, or moved it to a new epoch, is not
// stored over the peer's later decision; the heartbeat is still recorded. POST_ERROR is
// stored only while a dependency line still qualifies, and a clear is never refused.
func TestFleetRuntimeHoldNeedsTheRunningEpoch(t *testing.T) {
	e := driveFixture(t, 2, FleetSafetyRequest{})
	db := e.api.RDB.DB(e.ctx)
	postErr, rateLimit, clear := FleetHoldPostError, FleetHoldRateLimit, ""
	read := func() FleetOperationRuntime {
		var rt FleetOperationRuntime
		require.NoError(t, db.Where("operation_id = ?", e.op.ID).First(&rt).Error)
		return rt
	}
	var op FleetOperation
	require.NoError(t, db.First(&op, e.op.ID).Error)
	require.Equal(t, FleetDispatchRunning, op.Dispatch)
	var line FleetOperationLine
	require.NoError(t, db.Where("operation_id = ?", op.ID).Order("ordinal").First(&line).Error)
	failing := func(code string) {
		require.NoError(t, db.Model(&line).Updates(map[string]any{"attempts": 1, "last_error_code": code,
			"next_attempt_at": sql.NullTime{Time: time.Now().Add(time.Hour), Valid: true}}).Error)
	}

	failing(FleetHoldPostError)
	stale := op
	stale.ExecutionEpoch = op.ExecutionEpoch - 1
	e.api.touchFleetRuntime(e.ctx, &stale, nil, &postErr)
	require.Empty(t, read().HoldCode, "an earlier epoch's hold is not stored")

	fenceWaits := histogramCount(t, bulkMetrics.fenceWait.WithLabelValues("HOLD"))
	e.api.touchFleetRuntime(e.ctx, &op, nil, &postErr)
	rt := read()
	require.Equal(t, FleetHoldPostError, rt.HoldCode, "the running epoch stores its hold")
	require.Equal(t, fenceWaits+1, histogramCount(t, bulkMetrics.fenceWait.WithLabelValues("HOLD")), "the hold's fence wait is measured")
	// An explicit-list operation's dependency clock keeps its start across a gap with no pass.
	since := fleetClock().Add(-23 * time.Hour).Truncate(time.Second)
	require.NoError(t, db.Model(&FleetOperationRuntime{}).Where("operation_id = ?", op.ID).Updates(map[string]any{
		"hold_since": since, "hold_seen_at": fleetClock().Add(-time.Hour)}).Error)
	e.api.touchFleetRuntime(e.ctx, &op, nil, &postErr)
	require.True(t, read().HoldSince.Time.Equal(since), "an explicit list's dependency clock spans a gap")
	require.True(t, rt.HoldSince.Valid)
	e.api.touchFleetRuntime(e.ctx, &op, nil, &clear)
	require.Empty(t, read().HoldCode)

	failing("DEVICE_BUSY")
	e.api.touchFleetRuntime(e.ctx, &op, nil, &postErr)
	require.Empty(t, read().HoldCode, "a recovered dependency's POST_ERROR is not stored")
	e.api.touchFleetRuntime(e.ctx, &op, nil, &rateLimit)
	require.Equal(t, FleetHoldRateLimit, read().HoldCode, "a hold that is not a dependency's needs no line")

	require.NoError(t, db.Model(&FleetOperation{}).Where("id = ?", op.ID).Update("dispatch", FleetDispatchDispatched).Error)
	require.NoError(t, db.Model(&FleetOperationRuntime{}).Where("operation_id = ?", op.ID).Update("driver_seen_at", nil).Error)
	failing(FleetHoldPostError)
	e.api.touchFleetRuntime(e.ctx, &op, nil, &postErr)
	rt = read()
	require.Equal(t, FleetHoldRateLimit, rt.HoldCode, "a finished operation takes no new hold")
	require.True(t, rt.DriverSeenAt.Valid, "the heartbeat is still recorded")
	e.api.touchFleetRuntime(e.ctx, &op, nil, &clear)
	rt = read()
	require.Empty(t, rt.HoldCode, "a clear is stored after the operation finished")
	require.False(t, rt.HoldSince.Valid)
	require.False(t, rt.HoldSeenAt.Valid)
}

// A snapshot operation is not driven while activation is closed, so its dependency clock runs
// only while passes keep seeing the hold: after a gap longer than the stall window it restarts,
// and a hold that went stale through the gap never lends its age to the next failure.
func TestSnapshotDependencyClockRestartsAfterAGap(t *testing.T) {
	e := snapshotPostFixture(t, false, FleetConfigSetIntent{Key: "k", Unset: true})
	db := e.api.RDB.DB(e.ctx)
	require.NoError(t, db.Model(&e.line).Updates(map[string]any{"attempts": 1, "last_error_code": FleetHoldPostError,
		"next_attempt_at": sql.NullTime{Time: time.Now().Add(time.Hour), Valid: true}}).Error)
	since := fleetClock().Add(-23 * time.Hour).Truncate(time.Second)
	seen := func(ago time.Duration) {
		require.NoError(t, db.Model(&FleetOperationRuntime{}).Where("operation_id = ?", e.op.ID).Updates(map[string]any{
			"hold_code": FleetHoldPostError, "hold_since": since, "hold_seen_at": fleetClock().Add(-ago)}).Error)
	}
	read := func() FleetOperationRuntime {
		var rt FleetOperationRuntime
		require.NoError(t, db.Where("operation_id = ?", e.op.ID).First(&rt).Error)
		return rt
	}
	hold := FleetHoldPostError
	seen(time.Minute)
	e.api.touchFleetRuntime(e.ctx, e.op, nil, &hold)
	require.True(t, read().HoldSince.Time.Equal(since), "a hold a pass saw a minute ago keeps its start")
	seen(fleetExecutorStall + time.Minute)
	e.api.touchFleetRuntime(e.ctx, e.op, nil, &hold)
	rt := read()
	require.True(t, rt.HoldSince.Time.After(since.Add(22*time.Hour)), "a hold no pass saw for the stall window restarts")
	require.True(t, rt.HoldSince.Time.Equal(rt.HoldSeenAt.Time))
}

// A worker that waited for a replica posting slot checks the pinned rule again before it
// posts: withdrawn during that wait, it posts nothing.
func TestSnapshotScaleWorkerRechecksAfterTheSlotWait(t *testing.T) {
	e := driveFixture(t, 1, FleetSafetyRequest{})
	scaleDriver(t, e)
	c, _ := censusRoute(t, e.api)
	fleetDriverSlotHook = c.withdraw // after the loop's own check, while the worker waits
	t.Cleanup(func() { fleetDriverSlotHook = nil })
	res := e.drive(t)
	require.Zero(t, res.Posted)
	require.Equal(t, FleetHoldNotActivated, res.Hold)
	require.EqualValues(t, 1, e.count(t, FleetPostingPlanned))
}

// The second gauge read (holds and the not-advancing age) covers snapshot operations too,
// and counts only the active wave as runnable.
func TestSnapshotGaugesReadHoldsAndTheActiveWave(t *testing.T) {
	e := snapshotPostFixture(t, false, FleetConfigSetIntent{Key: "k", Unset: true})
	db := e.api.RDB.DB(e.ctx)
	past := sql.NullTime{Time: time.Now().Add(-5 * time.Minute), Valid: true}
	require.NoError(t, db.Model(&FleetOperation{}).Where("id = ?", e.op.ID).Update("state_changed_at", past).Error)
	require.NoError(t, db.Model(&FleetOperationRuntime{}).Where("operation_id = ?", e.op.ID).
		Updates(map[string]any{"last_progress_at": past}).Error)
	refresh := func() { require.NoError(t, e.api.refreshFleetMetrics(e.ctx)) }
	refresh()
	require.Positive(t, testutil.ToFloat64(bulkMetrics.oldestRunnable), "an active-wave line is runnable")
	var first FleetOperationLine
	require.NoError(t, db.Where("operation_id = ?", e.op.ID).First(&first).Error)
	require.NoError(t, db.Model(&FleetOperationLine{}).Where("operation_id = ?", e.op.ID).Update("wave_no", 7).Error)
	refresh()
	require.Zero(t, testutil.ToFloat64(bulkMetrics.oldestRunnable), "a later wave's line waits its turn")
	require.NoError(t, db.Model(&FleetOperationLine{}).Where("operation_id = ?", e.op.ID).Update("wave_no", first.WaveNo).Error)
	refresh()
	require.Positive(t, testutil.ToFloat64(bulkMetrics.oldestRunnable), "back in the active wave")
	e.api.fleetSnapshots = nil
	refresh()
	require.Zero(t, testutil.ToFloat64(bulkMetrics.oldestRunnable), "not runnable while activation is closed, hold or no hold")
	require.NoError(t, db.Model(&FleetOperationRuntime{}).Where("operation_id = ?", e.op.ID).
		Updates(map[string]any{"hold_code": FleetHoldNotActivated, "hold_seen_at": sql.NullTime{Time: time.Now(), Valid: true}}).Error)
	refresh()
	require.Equal(t, 1.0, testutil.ToFloat64(bulkMetrics.holds.WithLabelValues(FleetHoldNotActivated)))
}

// The second clock reading is judged against the read bound too: a stall that pushes the
// answer past the bound closes the lease even while the old one is still live.
func TestSnapshotScaleCensusRereadsTheReadBoundBeforeRenewing(t *testing.T) {
	c, clock := newScaleCensus()
	clean := []SnapshotScalePod{scalePod("self")}
	settle(t, c, clock, clean)
	opened := clock.now // the lease runs to opened+10s
	reads := 0
	c.now = func() time.Time {
		reads++
		if reads == 1 {
			return opened.Add(5500 * time.Millisecond)
		}
		return opened.Add(7500 * time.Millisecond)
	}
	c.observe(opened.Add(5*time.Second), clean, nil)
	c.now = func() time.Time { return opened.Add(7500 * time.Millisecond) }
	require.False(t, c.activated(), "an answer past the read bound must close, not renew")
}

// A withdrawal while the pass's last post runs still holds the pass NOT_ACTIVATED, and
// the pass leaves the stored hold alone: this replica's closed census must not mask a
// converged peer that is making progress on the same operation.
func TestSnapshotScaleWithdrawalDuringTheLastPostHolds(t *testing.T) {
	e := driveFixture(t, 1, FleetSafetyRequest{})
	scaleDriver(t, e)
	c, _ := censusRoute(t, e.api)
	db := e.api.RDB.DB(e.ctx)
	peer := sql.NullTime{Time: time.Now(), Valid: true}
	require.NoError(t, db.Model(&FleetOperationRuntime{}).Where("operation_id = ?", e.op.ID).
		Updates(map[string]any{"hold_code": "", "last_progress_at": peer}).Error)
	fleetPostHook = func(stage string, _ *gorm.DB) {
		if stage == "claimed" {
			c.withdraw()
		}
	}
	t.Cleanup(func() { fleetPostHook = nil })
	res := e.drive(t)
	require.Equal(t, FleetHoldNotActivated, res.Hold)
	var rt FleetOperationRuntime
	require.NoError(t, db.Where("operation_id = ?", e.op.ID).First(&rt).Error)
	require.Empty(t, rt.HoldCode, "the withdrawn replica's view is not stored over the shared row")
}
