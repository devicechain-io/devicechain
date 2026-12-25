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
}

func newRollingUpgrade(t *testing.T, f snapshotPlannerFixture) *rollingUpgrade {
	t.Helper()
	armed(t)
	dev := seedConfiguredDevice(t, f.api, f.ctx, []ConfigurationKey{{Key: "site", ValueType: "STRING"}})
	for ordinal := 1; ordinal <= 8; ordinal++ {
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
	r.clock = &scaleClock{now: time.Now()}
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

	// The previous release reserves and is interrupted in PLANNING, before any replica has
	// opted in. After the census opens, a new replica resumes the reservation through the
	// public path, and a retry of the finished request on the other is a replay.
	patch := &fleetSnapshotPatch{V: ledger.SnapshotPlanContractVersion, Keys: []FleetConfigSetIntent{*f.req.ConfigSet}}
	input := *f.req
	input.ConfigSet = nil
	_, err := r.old.planSnapshot(f.ctx, r.old.snapshotActivated, f.snap.ID, &input, "creator", patch,
		fleetSnapshotPlanHooks{beforeCommit: func(*gorm.DB) error { return errSnapshotTestInterrupted }})
	require.ErrorIs(t, err, errSnapshotTestInterrupted)
	reserved := f.op()
	require.NotNil(t, reserved)
	require.Equal(t, FleetDispatchPlanning, reserved.Dispatch)
	r.converge()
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
	r.retry(-time.Hour, 1, 5)
	r.retry(time.Hour, 3, 4, 7, 8)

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
func (r *rollingUpgrade) retry(offset time.Duration, ordinals ...int) {
	r.t.Helper()
	now, err := fleetDBNow(r.f.db)
	require.NoError(r.t, err)
	require.NoError(r.t, r.f.db.Model(&FleetOperationLine{}).
		Where("operation_id = ? AND ordinal IN ?", r.op.ID, ordinals).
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
	// A window created or rolled over during the pass starts again from nothing.
	if want > 0 {
		after, now, ok := r.instanceWindow()
		require.True(r.t, ok, "instance window charged")
		if had && before.Time.Equal(after.Time) {
			require.Equal(r.t, issued+want, now, "instance window charged")
		} else {
			require.Equal(r.t, want, now, "instance window charged")
		}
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
	f := snapshotPostPlanner(t, 8)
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
//   - the previous release takes due work from both ranges beside a live lease;
//   - departed membership is released, with due work left in both old ranges, so the
//     last replica posts the remainder.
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

	// The previous release drives by its own rule beside a's live lease: the snapshot's
	// whole wave, ignoring who owns which range. Due work now lies in both ranges (3 in
	// a's, 5 and 6 in b's), and it takes all of it without spending a scale window.
	r.retry(-time.Hour, 3)
	start, issued, _ := r.instanceWindow()
	result, err := r.old.DriveFleetOperation(r.f.ctx, r.op.Token, DefaultFleetCaps)
	require.NoError(t, err)
	require.Equal(t, 3, result.Posted)
	r.requirePosted(1, 2, 3, 5, 6)

	// a's census now sees it too. Both replicas leave both operations untouched, and the
	// previous release drives the explicit list.
	r.census(r.a)
	r.quiet(r.a, r.b)
	result, err = r.old.DriveFleetOperation(r.f.ctx, r.list.Token, DefaultFleetCaps)
	require.NoError(t, err)
	require.Equal(t, 2, result.Posted)
	require.True(t, result.Dispatched)
	after, now, _ := r.instanceWindow()
	require.Equal(t, start, after)
	require.Equal(t, issued, now, "the previous release spends none of the scale windows")
	r.extra = 2
	r.requirePosted(1, 2, 3, 5, 6)

	// It departs and the census settles. The ranges are a: 1-4 and b: 5-8; a's own range
	// has only a backing-off line left (4), so it steals b's due retry of 7.
	r.pods = append([]SnapshotScalePod(nil), r.base...)
	r.converge()
	r.drive(r.b, 0)
	r.retry(-time.Hour, 7)
	r.drive(r.a, 1)
	r.requirePosted(1, 2, 3, 5, 6, 7)

	// b departs with one due line left in each old range (4 and 8). Keeping its
	// membership would leave a on its own range, so 8 would wait behind a nonempty one.
	r.retry(-time.Hour, 4, 8)
	r.pods = []SnapshotScalePod{scalePod("a")}
	r.clock.advance(SnapshotScaleCensusPeriod)
	r.census(r.a)
	r.drive(r.a, 2)
	require.Equal(t, FleetDispatchDispatched, r.f.op().Dispatch)
	r.drive(r.a, 0)
	r.requirePosted(1, 2, 3, 4, 5, 6, 7, 8)
}
