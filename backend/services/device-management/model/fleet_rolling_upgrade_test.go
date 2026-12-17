// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// rollingUpgrade is one rolling upgrade of the device-management deployment: two
// replicas of this build (a, b), opted in and settled by the census, and a pod of the
// previous release (old) that never opts in and so runs the whole-wave rule. The
// previous release is a real Api with no census, not a row in the census listing: it
// selects, charges and posts through its own code beside the others.
type rollingUpgrade struct {
	t      *testing.T
	f      snapshotPlannerFixture
	a, b   *Api
	old    *Api
	pods   []SnapshotScalePod
	base   []SnapshotScalePod
	clock  *scaleClock
	op     *FleetOperation
	list   *FleetOperation // an explicit device list, driven by the same replicas
	grants int
	// extra counts revisions the explicit list wrote, beside the snapshot's.
	extra int
	// windows counts drives whose instance permit window was read before and after.
	windows int
}

func newRollingUpgrade(t *testing.T, f snapshotPlannerFixture) *rollingUpgrade {
	t.Helper()
	armed(t)
	dev := seedConfiguredDevice(t, f.api, f.ctx, []ConfigurationKey{{Key: "site", ValueType: "STRING"}})
	for ordinal := 1; ordinal <= 6; ordinal++ {
		if ordinal > 1 {
			var err error
			dev, err = f.api.CreateDevice(f.ctx, &DeviceCreateRequest{Token: fmt.Sprintf("d%d", ordinal), DeviceTypeToken: "sensor"})
			require.NoError(t, err)
		}
		require.NoError(t, f.db.Model(&FleetTargetSnapshotMember{}).
			Where("snapshot_id = ? AND ordinal = ?", f.snap.ID, ordinal).Updates(map[string]any{
			"device_id": dev.ID, "device_incarnation": deviceIncarnationOf(dev.ID), "device_token": dev.Token,
		}).Error)
	}
	r := &rollingUpgrade{t: t, f: f, a: f.api, b: NewApi(f.api.RDB), old: NewApi(f.api.RDB),
		base: []SnapshotScalePod{scalePod("b"), scalePod("a")}}
	r.pods = append([]SnapshotScalePod(nil), r.base...)
	// The clock starts early enough that the settle period ends at the present: census
	// leases bound real transaction contexts, so it must not run far ahead of real time.
	r.clock = &scaleClock{now: time.Now().Add(-snapshotScaleSettle - SnapshotScaleCensusPeriod)}
	standing := &fakeStanding{answer: map[string]bool{alice.Name: true}}
	for i, api := range []*Api{r.b, r.a} {
		api.FleetCeiling = f.api.FleetCeiling
		api.PrincipalStanding = standing
		api.EnableSnapshotScalePreview(r.base[i].UID, func(context.Context) ([]SnapshotScalePod, error) { return r.pods, nil })
		api.snapshotScale.now = func() time.Time { return r.clock.now }
	}
	r.old.FleetCeiling = f.api.FleetCeiling
	r.old.PrincipalStanding = standing
	// Activated by the rollout fence, as the previous release was, and never by a census.
	activateSnapshotFixture(t, r.old)
	r.converge()

	// A reservation interrupted in PLANNING is resumed by the other replica through the
	// public path, and a retry of the finished request on the first replica is a replay.
	patch := &fleetSnapshotPatch{V: ledger.SnapshotPlanContractVersion, Keys: []FleetConfigSetIntent{*f.req.ConfigSet}}
	input := *f.req
	input.ConfigSet = nil
	_, err := r.a.planSnapshot(f.ctx, r.a.snapshotActivated, f.snap.ID, &input, "creator", patch,
		fleetSnapshotPlanHooks{beforeCommit: func(*gorm.DB) error { return errSnapshotTestInterrupted }})
	require.ErrorIs(t, err, errSnapshotTestInterrupted)
	reserved := f.op()
	require.NotNil(t, reserved)
	require.Equal(t, FleetDispatchPlanning, reserved.Dispatch)
	op, err := r.b.CreateFleetSnapshotOperation(f.ctx, &f.snap.Token, f.req, nil, nil, "creator")
	require.NoError(t, err)
	require.Equal(t, reserved.ID, op.ID)
	require.Equal(t, FleetDispatchReady, op.Dispatch)
	replay, err := r.a.CreateFleetSnapshotOperation(f.ctx, &f.snap.Token, f.req, nil, nil, "creator")
	require.NoError(t, err)
	require.Equal(t, op.ID, replay.ID)
	require.Equal(t, op.ContractDigest, replay.ContractDigest)
	cleanupFleetTestOperation(t, r.a, f.ctx, op.Token)
	r.op, err = r.a.StartFleetOperation(f.ctx, op.Token, op.ContractDigest, alice)
	require.NoError(t, err)

	// An explicit device list started before the overlap: only a replica on the
	// whole-wave rule, or a settled one, may drive it.
	var tokens []string
	for _, token := range []string{"x1", "x2"} {
		_, err := f.api.CreateDevice(f.ctx, &DeviceCreateRequest{Token: token, DeviceTypeToken: "sensor"})
		require.NoError(t, err)
		tokens = append(tokens, token)
	}
	value := "v1"
	r.list, err = f.api.CreateFleetOperation(f.ctx, &FleetOperationCreateRequest{Token: "explicit", Name: "n", Kind: FleetKindConfigSet,
		DeviceTokens: tokens, ConfigSet: &FleetConfigSetIntent{Key: "site", ValueType: "STRING", Value: &value}}, "creator")
	require.NoError(t, err)
	cleanupFleetTestOperation(t, r.a, f.ctx, r.list.Token)
	r.list, err = f.api.StartFleetOperation(f.ctx, r.list.Token, r.list.ContractDigest, alice)
	require.NoError(t, err)

	// Each range has a due retry, a first attempt and a retry still backing off.
	r.retry(1, 4, -time.Hour)
	r.retry(3, 6, time.Hour)

	prev := fleetPermitHook
	fleetPermitHook = func(_ time.Time, n int) { r.grants += n }
	t.Cleanup(func() { fleetPermitHook = prev })
	return r
}

// converge runs censuses on both replicas until both are clean at the settle period.
func (r *rollingUpgrade) converge() {
	r.t.Helper()
	for elapsed := time.Duration(0); elapsed <= snapshotScaleSettle; elapsed += SnapshotScaleCensusPeriod {
		r.clock.advance(SnapshotScaleCensusPeriod)
		for _, api := range []*Api{r.a, r.b} {
			require.NoError(r.t, api.RunSnapshotScaleCensus(r.f.ctx))
			require.Equal(r.t, elapsed == snapshotScaleSettle, api.FleetScalePacing(), "clean for %v", elapsed)
		}
	}
}

func (r *rollingUpgrade) census(apis ...*Api) {
	r.t.Helper()
	for _, api := range apis {
		require.NoError(r.t, api.RunSnapshotScaleCensus(r.f.ctx))
	}
}

// retry gives the snapshot's lines a prior attempt due at the offset from the database clock.
func (r *rollingUpgrade) retry(first, second int, offset time.Duration) {
	r.t.Helper()
	now, err := fleetDBNow(r.f.db)
	require.NoError(r.t, err)
	require.NoError(r.t, r.f.db.Model(&FleetOperationLine{}).
		Where("operation_id = ? AND ordinal IN (?, ?)", r.op.ID, first, second).
		Updates(map[string]any{"attempts": 1, "next_attempt_at": now.Add(offset)}).Error)
}

func (r *rollingUpgrade) runtime(op *FleetOperation) FleetOperationRuntime {
	r.t.Helper()
	var rt FleetOperationRuntime
	require.NoError(r.t, r.f.db.Where("operation_id = ?", op.ID).First(&rt).Error)
	return rt
}

func (r *rollingUpgrade) instanceWindow() (sql.NullTime, int, bool) {
	r.t.Helper()
	var w struct {
		WindowStart sql.NullTime
		Issued      int
	}
	tx := r.f.db.Raw("SELECT window_start, issued FROM fleet_scale_pace_windows WHERE scope = 'instance' AND tenant_id = ''").Scan(&w)
	require.NoError(r.t, tx.Error)
	return w.WindowStart, w.Issued, tx.RowsAffected == 1
}

// drive runs one pass of the snapshot operation and requires exactly want permits charged and posted.
func (r *rollingUpgrade) drive(api *Api, want int) *FleetDriveResult {
	r.t.Helper()
	before, issued, had := r.instanceWindow()
	granted := r.grants
	result, err := api.DriveFleetOperation(r.f.ctx, r.op.Token, DefaultFleetCaps)
	require.NoError(r.t, err)
	require.Equal(r.t, want, r.grants-granted, "permits charged")
	require.Equal(r.t, want, result.Posted, "%+v", result)
	// The shared window is the tenant and instance budget: it moves by what was granted.
	// A window that rolled over during the pass starts again from nothing, so it proves nothing.
	if after, now, ok := r.instanceWindow(); had && ok && want > 0 && before.Time.Equal(after.Time) {
		require.Equal(r.t, issued+want, now, "instance window charged")
		r.windows++
	}
	return result
}

// quiet requires a withdrawn or unconverged replica to leave both operations alone: nothing
// charged or posted, no hold reported, and not a write to either shared runtime row.
func (r *rollingUpgrade) quiet(apis ...*Api) {
	r.t.Helper()
	snapshot, list := r.runtime(r.op), r.runtime(r.list)
	posted := r.posted()
	for _, api := range apis {
		require.False(r.t, api.FleetScalePacing())
		for _, op := range []*FleetOperation{r.op, r.list} {
			granted := r.grants
			result, err := api.DriveFleetOperation(r.f.ctx, op.Token, DefaultFleetCaps)
			require.NoError(r.t, err)
			require.Equal(r.t, FleetDriveResult{}, *result, op.Token)
			require.Equal(r.t, granted, r.grants, "permits charged for %s", op.Token)
		}
	}
	require.Equal(r.t, snapshot, r.runtime(r.op), "the snapshot's runtime row was written")
	require.Equal(r.t, list, r.runtime(r.list), "the explicit list's runtime row was written")
	require.Equal(r.t, posted, r.posted())
}

// posted lists the snapshot's POSTED ordinals and checks every other line is still PLANNED.
func (r *rollingUpgrade) posted() []int32 {
	r.t.Helper()
	var got []int32
	for _, line := range r.f.lines(r.op) {
		if line.Posting == FleetPostingPosted {
			got = append(got, line.Ordinal)
		} else {
			require.Equal(r.t, FleetPostingPlanned, line.Posting)
		}
	}
	return got
}

func (r *rollingUpgrade) requirePosted(want ...int32) {
	r.t.Helper()
	require.Equal(r.t, want, append([]int32(nil), r.posted()...))
	require.EqualValues(r.t, int64(len(want)+r.extra), countRevisions(r.t, r.a, r.f.ctx))
}

// overlap puts a pod into the census listing, runs the replicas' censuses and requires
// both to withdraw and to leave both operations untouched; the pod then finishes and the
// census settles again. The pod differs from the replicas in only the field it is given.
func (r *rollingUpgrade) overlap(mismatch func(*SnapshotScalePod)) {
	r.t.Helper()
	pod := scalePod("old")
	mismatch(&pod)
	r.pods = append(append([]SnapshotScalePod(nil), r.base...), pod)
	r.clock.advance(SnapshotScaleCensusPeriod)
	r.census(r.a, r.b)
	r.quiet(r.a, r.b)
	r.pods = append([]SnapshotScalePod(nil), r.base...)
	r.converge()
}

func TestFleetRollingUpgradeSelection(t *testing.T) {
	f := snapshotPostPlanner(t, 6)
	require.NoError(t, schema.NewFleetScalePacingSchema().Migrate(f.api.RDB.Database))
	installWaveRecount(t, f)
	checkRollingUpgradeSelection(t, f)
}

// The scenario runs on SQLite and, under fleetpg, against the deployed triggers.
// Each step has a defect only it can tell from a clean run:
//   - a pod of another image, another digest, or one not opted in must each withdraw
//     the census alone (dropping any one comparison from snapshotScaleClean);
//   - the previous release's own Api drives an explicit list while the replicas are
//     unconverged, and they charge and post nothing (dropping the early return in
//     DriveFleetOperation, which the snapshot operation alone cannot show because
//     activation also hides it);
//   - one replica withdraws first and the other keeps to its own range;
//   - a settled replica that has finished its range steals the other's due retry;
//   - departed membership is released so the last replica posts the remainder.
func checkRollingUpgradeSelection(t *testing.T, f snapshotPlannerFixture) {
	t.Helper()
	r := newRollingUpgrade(t, f)

	r.overlap(func(p *SnapshotScalePod) { p.OptedIn = false })
	r.overlap(func(p *SnapshotScalePod) { p.Image = "previous" })
	r.overlap(func(p *SnapshotScalePod) { p.ImageID = "previous@sha256:" + fmt.Sprintf("%064d", 7) })

	// The previous release is live. Replica b's census sees it first: a still holds the
	// lease its last clean census renewed, so a drives its own range and no other.
	previous := scalePod("old")
	previous.Image, previous.ImageID, previous.OptedIn = "previous", "previous@sha256:"+fmt.Sprintf("%064d", 7), false
	r.pods = append(append([]SnapshotScalePod(nil), r.base...), previous)
	r.clock.advance(SnapshotScaleCensusPeriod)
	r.census(r.b)
	r.quiet(r.b)
	require.True(t, r.a.FleetScalePacing(), "a's lease outlives b's census")
	r.drive(r.a, 2)
	r.requirePosted(1, 2)
	r.census(r.a)
	r.quiet(r.a, r.b)

	// With every replica withdrawn the previous release drives by its own rule: the
	// snapshot's whole wave, ignoring who owns which range, and the explicit list. It
	// spends none of the scale windows.
	start, issued, _ := r.instanceWindow()
	result, err := r.old.DriveFleetOperation(r.f.ctx, r.op.Token, DefaultFleetCaps)
	require.NoError(t, err)
	require.Equal(t, 2, result.Posted)
	r.requirePosted(1, 2, 4, 5)
	result, err = r.old.DriveFleetOperation(r.f.ctx, r.list.Token, DefaultFleetCaps)
	require.NoError(t, err)
	require.Equal(t, 2, result.Posted)
	require.True(t, result.Dispatched)
	after, now, _ := r.instanceWindow()
	require.Equal(t, start, after)
	require.Equal(t, issued, now, "the previous release spends none of the scale windows")
	r.extra = 2
	r.requirePosted(1, 2, 4, 5)

	// It departs; the census settles; each replica now posts only its own range.
	r.pods = append([]SnapshotScalePod(nil), r.base...)
	r.converge()
	r.drive(r.b, 0)

	// a's range has nothing due (3 backs off), so a steals b's due retry of ordinal 6.
	r.retry(6, 6, -time.Hour)
	r.drive(r.a, 1)
	r.requirePosted(1, 2, 4, 5, 6)

	// b departs: keeping its membership would strand ordinal 3 behind a nonempty range.
	r.pods = []SnapshotScalePod{scalePod("a")}
	r.clock.advance(SnapshotScaleCensusPeriod)
	r.census(r.a)
	r.retry(3, 3, -time.Hour)
	r.drive(r.a, 1)
	require.Equal(t, FleetDispatchDispatched, r.f.op().Dispatch)
	r.drive(r.a, 0)
	r.requirePosted(1, 2, 3, 4, 5, 6)
	require.NotZero(t, r.windows, "no drive proved the shared permit window")
}
