// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func scaleDriver(t *testing.T, e *driveEnv) {
	t.Helper()
	require.False(t, e.api.FleetScalePacing())
	require.NoError(t, schema.NewFleetScalePacingSchema().Migrate(e.api.RDB.Database))
	e.api.fleetDriver.scale = true
}

func TestFleetPacingTierAndTenantShares(t *testing.T) {
	e := driveFixture(t, 1, FleetSafetyRequest{})
	op := e.current(t)
	op.TargetKind, op.EffPostsPerSecond = fleetTargetKindSnapshot, 400
	e.api.FleetCeiling = snapshotTier(t, `{"fleetAttemptsPerSecond":400}`)
	caps, err := e.api.fleetPacingCaps(e.ctx, op, DefaultFleetCaps, e.api.FleetScalePacing())
	require.NoError(t, err)
	require.Equal(t, FleetCaps{50, 500}, caps, "tier cannot change overlap pacing")
	scaleDriver(t, e)
	caps, err = e.api.fleetPacingCaps(e.ctx, op, DefaultFleetCaps, e.api.FleetScalePacing())
	require.NoError(t, err)
	require.Equal(t, FleetCaps{400, 500}, caps)
	check := func(want int) {
		t.Helper()
		got, err := e.api.fleetAllowed(e.ctx, op, caps, e.api.FleetScalePacing())
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
	check(400)
	other := &FleetOperation{Token: "other", Dispatch: FleetDispatchRunning,
		Kind: FleetKindConfigSet, TargetKind: fleetTargetKindDeviceList, DriverProtocol: 1}
	require.NoError(t, e.api.RDB.DB(core.WithTenant(context.Background(), "other")).Create(other).Error)
	check(250)
	e.second(t)
	check(125)
	op.EffPostsPerSecond = 17
	check(17)
	e.api.FleetCeiling = nil
	_, err = e.api.fleetPacingCaps(e.ctx, op, DefaultFleetCaps, e.api.FleetScalePacing())
	require.Error(t, err)
	list, err := e.api.fleetPacingCaps(e.ctx, e.op, FleetCaps{400, 900}, e.api.FleetScalePacing())
	require.NoError(t, err)
	require.Equal(t, FleetCaps{50, 500}, list)
}

func TestSnapshotDriverRefreshesTierBeforeGrant(t *testing.T) {
	e := snapshotPostFixture(t, false, FleetConfigSetIntent{Key: "k", Unset: true})
	require.NoError(t, schema.NewFleetScalePacingSchema().Migrate(e.api.RDB.Database))
	e.api.fleetDriver.scale = true
	e.api.PrincipalStanding = &fakeStanding{answer: map[string]bool{alice.Name: true}}
	e.api.FleetCeiling = nil
	grants, attempts := 0, 0
	fleetPermitHook = func(_ time.Time, n int) { grants += n }
	fleetEffectHook = func() { attempts++ }
	t.Cleanup(func() { fleetPermitHook, fleetEffectHook = nil, nil })
	_, err := e.api.DriveFleetOperation(e.ctx, e.op.Token, DefaultFleetCaps)
	require.Error(t, err)
	require.Zero(t, grants)
	require.Zero(t, attempts)
	require.Equal(t, FleetPostingPlanned, e.reload(t).Posting)
	assertNoSnapshotEffect(t, e)
	e.api.FleetCeiling = snapshotTier(t, "{}")
	result, err := e.api.DriveFleetOperation(e.ctx, e.op.Token, DefaultFleetCaps)
	require.NoError(t, err)
	require.Equal(t, 1, grants)
	require.Equal(t, 1, attempts)
	require.Equal(t, 1, result.Posted)
}

func TestFleetSharedPermitsSurviveRestartAndSkew(t *testing.T) {
	e := driveFixture(t, 1, FleetSafetyRequest{})
	scaleDriver(t, e)
	e.second(t)
	second, err := e.api.fleetOperationByToken(e.ctx, "drv2")
	require.NoError(t, err)
	other := core.WithTenant(context.Background(), "other")
	require.NoError(t, e.api.RDB.DB(other).Create(&FleetOperationRuntime{OperationId: 99}).Error)
	caps := FleetCaps{7, 10}
	grant := func(ctx context.Context, id uint, want int, skew time.Duration, expect int) {
		t.Helper()
		replica := NewApi(e.api.RDB)
		replica.fleetDriver.scale = true
		got, err := replica.acquireFleetPermits(ctx, id, fleetTargetKindDeviceList, want, 5, e.now.Add(skew), caps, replica.fleetScaleMode())
		require.NoError(t, err)
		require.Equal(t, expect, got)
	}
	_, err = e.api.AcquireFleetPermits(other, e.op.ID, 1, 5, e.now)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = e.api.AcquireFleetPermits(context.Background(), e.op.ID, 1, 5, e.now)
	require.ErrorIs(t, err, core.ErrNoTenant)
	grant(e.ctx, e.op.ID, 4, time.Hour, 4)
	grant(e.ctx, e.op.ID, 4, -time.Hour, 1)
	grant(e.ctx, second.ID, 5, time.Hour, 2)
	grant(other, 99, 5, 0, 3)
	e.now = e.now.Add(999 * time.Millisecond)
	grant(other, 99, 5, time.Hour, 0)
	e.now = e.now.Add(time.Millisecond)
	grant(other, 99, 5, -time.Hour, 5)
}

func TestFleetScaleDriverBothTenantsProgress(t *testing.T) {
	e := driveFixture(t, 5, FleetSafetyRequest{})
	scaleDriver(t, e)
	other := core.WithTenant(context.Background(), "other")
	dev := seedConfiguredDevice(t, e.api, other, []ConfigurationKey{{Key: "k", ValueType: "STRING"}})
	req := setReq("other", dev.Token)
	req.ConfigSet.Key = "k"
	op, err := e.api.CreateFleetOperation(other, req, "creator")
	require.NoError(t, err)
	_, err = e.api.StartFleetOperation(other, op.Token, op.ContractDigest, alice)
	require.NoError(t, err)
	original := DefaultFleetCaps
	t.Cleanup(func() { DefaultFleetCaps = original })
	DefaultFleetCaps.InstancePostsPerSecond = 2
	require.NoError(t, e.api.RunFleetDriver(context.Background()))
	require.EqualValues(t, 1, e.count(t, FleetPostingPosted))
	var posted int64
	require.NoError(t, e.api.RDB.DB(other).Model(&FleetOperationLine{}).
		Where("operation_id = ? AND posting = ?", op.ID, FleetPostingPosted).Count(&posted).Error)
	require.EqualValues(t, 1, posted)
	var spent int
	require.NoError(t, e.api.RDB.DB(e.ctx).Raw("SELECT issued FROM fleet_scale_pace_windows WHERE scope = 'instance'").Row().Scan(&spent))
	require.Equal(t, 2, spent)
}

func TestFleetMixedAllowances(t *testing.T) {
	e := driveFixture(t, 1, FleetSafetyRequest{})
	scaleDriver(t, e)
	e.second(t)
	snap, err := e.api.fleetOperationByToken(e.ctx, "drv2")
	require.NoError(t, err)
	for _, snapshotFirst := range []bool{true, false, true, false} {
		grant := func(id uint, kind string, rate, want, expected int) {
			t.Helper()
			n, err := e.api.acquireFleetPermits(e.ctx, id, kind, want, rate, e.now, FleetCaps{rate, 120}, e.api.fleetScaleMode())
			require.NoError(t, err)
			require.Equal(t, expected, n)
		}
		list := func() {
			grant(e.op.ID, fleetTargetKindDeviceList, 50, 32, 32)
			grant(e.op.ID, fleetTargetKindDeviceList, 50, 32, 18)
		}
		if !snapshotFirst {
			list()
		}
		for range 2 {
			grant(snap.ID, fleetTargetKindSnapshot, 400, 32, 32)
		}
		if snapshotFirst {
			list()
		}
		// Both classes spent 114 in total. Only six instance slots remain.
		grant(snap.ID, fleetTargetKindSnapshot, 400, 32, 6)
		grant(snap.ID, fleetTargetKindSnapshot, 400, 32, 0)
		e.now = e.now.Add(time.Second)
	}
}

func TestFleetScalePermitRollback(t *testing.T) {
	e := driveFixture(t, 1, FleetSafetyRequest{})
	scaleDriver(t, e)
	db := e.api.RDB.DB(e.ctx)
	require.NoError(t, db.Exec(`CREATE TRIGGER interrupt BEFORE UPDATE OF pace_issued ON fleet_operation_runtime
		BEGIN SELECT RAISE(ABORT, 'lost update'); END`).Error)
	got, err := e.api.AcquireFleetPermits(e.ctx, e.op.ID, 5, 5, e.now)
	require.Error(t, err)
	require.Zero(t, got)
	var rows int
	require.NoError(t, db.Raw("SELECT count(*) FROM fleet_scale_pace_windows").Row().Scan(&rows))
	require.Zero(t, rows)
}

func TestFleetScaleReplicaContention(t *testing.T) {
	e := driveFixture(t, 1, FleetSafetyRequest{})
	scaleDriver(t, e)
	e.second(t)
	op, err := e.api.fleetOperationByToken(e.ctx, "drv2")
	require.NoError(t, err)
	// SQLite serializes transactions on one connection. The integration
	// test exercises the same race with PostgreSQL row locks.
	pool, err := e.api.RDB.Database.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	var wg sync.WaitGroup
	var results [24]int
	var errs [24]error
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			api := NewApi(e.api.RDB)
			api.fleetDriver.scale = true
			id := []uint{op.ID, e.op.ID}[i%2]
			results[i], errs[i] = api.AcquireFleetPermits(e.ctx, id, 7, 50, time.Time{})
		}()
	}
	wg.Wait()
	total := 0
	for i, n := range results {
		require.NoError(t, errs[i])
		total += n
	}
	require.Equal(t, 50, total)
}

func TestFleetScaleRetryStormSpendsOneBatchAtATime(t *testing.T) {
	rate := int32(50)
	e := driveFixture(t, 51, FleetSafetyRequest{MaxPostsPerSecond: &rate})
	scaleDriver(t, e)
	var fetched int64
	require.NoError(t, e.api.RDB.Database.Callback().Query().After("gorm:query").Register("test:due_rows", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*[]FleetOperationLine); ok {
			fetched = max(fetched, tx.RowsAffected)
		}
	}))
	original := fleetTryDeviceLock
	t.Cleanup(func() { fleetTryDeviceLock = original })
	fleetTryDeviceLock = func(context.Context, *gorm.DB, uint) (bool, error) {
		return false, &AttributeWriteBusyError{}
	}
	for _, want := range []int{32, 18, 0} {
		// Force every retry due again within this same permit window.
		require.NoError(t, e.api.RDB.DB(e.ctx).Model(&FleetOperationLine{}).
			Where("operation_id = ?", e.op.ID).Update("next_attempt_at", e.now.Add(-time.Second)).Error)
		fetched = 0
		r := e.drive(t)
		require.EqualValues(t, 32, fetched, "bound the due query independently of grants")
		require.Equal(t, want, r.Retried)
		require.Zero(t, r.Posted)
	}
	var windows []fleetPaceWindow
	require.NoError(t, e.api.RDB.DB(e.ctx).Raw("SELECT * FROM fleet_scale_pace_windows").Scan(&windows).Error)
	require.Len(t, windows, 2)
	for _, w := range windows {
		require.Equal(t, 50, w.Issued)
	}
}

func TestFleetScaleReplicaSlots(t *testing.T) {
	e := driveFixture(t, 1, FleetSafetyRequest{})
	scaleDriver(t, e)
	ctx, cancel := context.WithTimeout(e.ctx, time.Second)
	defer cancel()
	for range 16 {
		release, err := e.api.acquireFleetDriverPost(ctx)
		require.NoError(t, err)
		defer release()
	}
	require.Equal(t, 16, cap(e.api.fleetDriver.posts))
	cancel()
	_, err := e.api.acquireFleetDriverPost(ctx)
	require.ErrorIs(t, err, context.Canceled)
}

// One acquisition never charges more than a batch, whatever the windows allow,
// so a caller that asks for more cannot pre-spend the second's budget.
func TestFleetScalePermitsGrantOneBatch(t *testing.T) {
	e := driveFixture(t, 1, FleetSafetyRequest{})
	scaleDriver(t, e)
	got, err := e.api.acquireFleetPermits(e.ctx, e.op.ID, fleetTargetKindSnapshot, 100, 400, time.Time{}, FleetCaps{400, 500}, e.api.fleetScaleMode())
	require.NoError(t, err)
	require.Equal(t, fleetScaleBatch, got)
}
