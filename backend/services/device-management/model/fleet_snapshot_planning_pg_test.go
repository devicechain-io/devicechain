// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package model

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/ledger"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func newSnapshotPlannerPG(t *testing.T, n int, complete bool) snapshotPlannerFixture {
	t.Helper()
	api, ctx := newF6SPostgres(t)
	return seedSnapshotPlanner(t, api, ctx, n, complete)
}

func TestFleetPGSnapshotPlanReplay(t *testing.T) {
	snapshotPlannerReplay(newSnapshotPlannerPG(t, 2, true), f6sResult)
}

func TestFleetPGSnapshotPlanAfterCommit(t *testing.T) {
	f := newSnapshotPlannerPG(t, fleetSnapshotPlanChunk+3, true)
	_, err := f.api.CreateDeviceType(f.ctx, &DeviceTypeCreateRequest{Token: "sensor"})
	require.NoError(t, err)
	replacement, err := f.api.CreateDevice(f.ctx, &DeviceCreateRequest{Token: "d1", DeviceTypeToken: "sensor"})
	require.NoError(t, err)
	require.NotEqualValues(t, 1000, replacement.ID)
	snapshotPlannerAfterCommit(f, f6sResult)
}

func TestFleetPGSnapshotPlanRollback(t *testing.T) {
	snapshotPlannerRollback(newSnapshotPlannerPG(t, fleetSnapshotPlanChunk+3, true), f6sResult)
}

func TestFleetPGSnapshotPlanDuplicate(t *testing.T) {
	snapshotPlannerDuplicate(newSnapshotPlannerPG(t, fleetSnapshotPlanChunk+3, true), f6sResult)
}

func TestFleetPGSnapshotPlanIncomplete(t *testing.T) {
	snapshotPlannerIncomplete(newSnapshotPlannerPG(t, 2, false), f6sResult)
}

func TestFleetPGSnapshotPlanSourceVerification(t *testing.T) {
	snapshotPlannerVerification(newSnapshotPlannerPG(t, 2, true), f6sResult, true)
}

func TestFleetPGSnapshotPlanDurableVerification(t *testing.T) {
	snapshotPlannerVerification(newSnapshotPlannerPG(t, 2, true), f6sResult, false)
}

func TestFleetPGSnapshotPlanRefusals(t *testing.T) {
	snapshotPlannerRefusals(newSnapshotPlannerPG(t, fleetSnapshotPlanCap+1, true), f6sResult)
}

func TestFleetPGSnapshotPlanAbandonedRecovery(t *testing.T) {
	snapshotPlannerBackgroundRecovery(newSnapshotPlannerPG(t, fleetSnapshotPlanChunk+3, true), f6sResult, false)
}

func TestFleetPGSnapshotPlanSealedRecovery(t *testing.T) {
	snapshotPlannerBackgroundRecovery(newSnapshotPlannerPG(t, 2, true), f6sResult, true)
}

func TestFleetPGSnapshotPlanHoldsSourceLockThroughChunk(t *testing.T) {
	f := newSnapshotPlannerPG(t, 1, true)
	ctx, cancel := context.WithTimeout(f.ctx, 10*time.Second)
	defer cancel()
	lockSource := func() error {
		// Starting from the pool forces a second connection when the planner's
		// transaction is still open. This lock would allow a mere KEY SHARE.
		return f.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var snap FleetTargetSnapshot
			return tx.Clauses(clause.Locking{Strength: "NO KEY UPDATE", Options: "NOWAIT"}).First(&snap, f.snap.ID).Error
		})
	}

	var duringChunk error
	op, err := f.plan(fleetSnapshotPlanHooks{beforeCommit: func(*gorm.DB) error {
		duringChunk = lockSource()
		return nil
	}})
	require.NoError(t, err)
	require.Equal(t, FleetDispatchReady, op.Dispatch)
	require.NoError(t, lockSource(), "the source row must be lockable after the planner commits")
	var pgErr *pgconn.PgError
	require.ErrorAs(t, duringChunk, &pgErr)
	require.Equal(t, "55P03", pgErr.Code, "the source row must still be locked at the chunk's commit boundary")
}

func TestFleetPGSnapshotPlanExpiryRace(t *testing.T) {
	f := newSnapshotPlannerPG(t, fleetSnapshotPlanChunk+3, true)
	openTheEngine(t)
	dev := seedConfiguredDevice(t, f.api, f.ctx, []ConfigurationKey{{Key: "k", ValueType: "STRING"}})
	f6sOperation(t, f.api, f.ctx, "neighbor", []string{dev.Token})
	baseline := f.usage()
	require.Equal(t, snapshotPlannerUsage{0, 1, 1}, baseline)
	_, err := f.plan(fleetSnapshotPlanHooks{afterCommit: func() error { return errSnapshotTestInterrupted }})
	require.ErrorIs(t, err, errSnapshotTestInterrupted)
	op := f.op()
	require.NotNil(t, op)
	require.Len(t, f.lines(op), fleetSnapshotPlanChunk)
	require.NoError(t, f.api.expireFleetTargetSnapshot(f.ctx, f.snap.ID))
	resume := make(chan error, 1)
	expire := make(chan error, 1)
	tenant, _ := core.TenantFromContext(f.ctx)
	require.NoError(t, f.db.Transaction(func(tx *gorm.DB) error {
		if err := fleetLock(tx, fleetOpKey(tenant, op.ID), false); err != nil {
			return err
		}
		go func() {
			_, err := f.plan(fleetSnapshotPlanHooks{})
			resume <- err
		}()
		go func() { expire <- f.api.expireFleetSnapshotPlan(f.ctx, op.ID) }()
		// Both contenders must be waiting for this operation fence before either
		// can observe and release the expired reservation.
		waiters := 0
		require.Eventually(t, func() bool {
			const lockWaiters = "SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND database = (SELECT oid FROM pg_database WHERE datname = current_database()) AND NOT granted"
			return f.db.Raw(lockWaiters).Scan(&waiters).Error == nil && waiters == 2
		}, time.Second, 10*time.Millisecond)
		return nil
	}))
	require.NoError(t, <-expire)
	snapshotPlannerCheckExpiry(f, f6sResult, <-resume, baseline)
}

func TestFleetPGSnapshotPlanConcurrentReservation(t *testing.T) {
	f := newSnapshotPlannerPG(t, fleetSnapshotPlanChunk+3, true)
	n := f.snap.DeviceCount
	// Two existing planning headers leave exactly enough unposted capacity
	// for this snapshot. Retained and unstarted operation limits stay clear.
	for i, count := range []int32{ledger.TenantUnpostedLines / 2, ledger.TenantUnpostedLines/2 - n} {
		token := []string{"padding-a", "padding-b"}[i]
		op := FleetOperation{Token: token, Name: token, Kind: FleetKindConfigSet, Dispatch: FleetDispatchPlanning,
			DriverProtocol: 1, TargetCount: count, TargetKind: fleetTargetKindDeviceList, Intent: "{}",
			RequestDigest: "padding", Initiator: "creator"}
		require.NoError(t, f.db.Create(&op).Error)
	}
	type result struct {
		op  *FleetOperation
		err error
	}
	start := make(chan struct{})
	done := make(chan result, 2)
	for range 2 {
		go func() {
			<-start
			op, err := f.plan(fleetSnapshotPlanHooks{})
			done <- result{op, err}
		}()
	}
	close(start)
	a, b := <-done, <-done
	type verdict struct {
		SameReady bool
		Usage     snapshotPlannerUsage
	}
	f6sResult(t, "racing request tokens share the last reservation",
		verdict{true, snapshotPlannerUsage{int64(ledger.TenantUnpostedLines) - int64(n), int64(n), int64(ledger.TenantUnpostedLines)}},
		verdict{a.err == nil && b.err == nil && a.op != nil && b.op != nil && a.op.ID == b.op.ID &&
			a.op.Dispatch == FleetDispatchReady && b.op.Dispatch == FleetDispatchReady, f.usage()})
}

func TestFleetPGSnapshotPlanPreStart(t *testing.T) {
	api, ctx := newF6SPostgres(t)
	openTheEngine(t)
	seedConfiguredDevice(t, api, ctx, []ConfigurationKey{{Key: "k", ValueType: "STRING"}})
	op, lines := f6sOperation(t, api, ctx, "ready", []string{"dev"})
	got, err := api.PostFleetLine(ctx, op.ID, lines[0].ID, FleetLease{Epoch: op.ExecutionEpoch,
		Grantee: op.Grantee, Deadline: time.Now().Add(time.Minute)})
	require.NoError(t, err)
	require.NoError(t, api.RDB.DB(ctx).First(&lines[0], lines[0].ID).Error)
	f6sResult(t, "direct post requires a start", string(FleetPostFenceRefused)+"/PLANNED", string(got.Outcome)+"/"+lines[0].Posting)
}

func TestFleetPGSnapshotPlanProtocolOne(t *testing.T) {
	f, newer, _, _ := runningSnapshotPlanForTest(t)
	api, ctx := f.api, f.ctx
	openTheEngine(t)
	_, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: "legacy", DeviceTypeToken: "sensor"})
	require.NoError(t, err)
	op, lines := f6sOperation(t, api, ctx, "protocol-one", []string{"legacy"})
	cleanupFleetTestOperation(t, api, ctx, op.Token)
	started, err := api.StartFleetOperation(ctx, op.Token, op.ContractDigest, alice)
	require.NoError(t, err)
	api.PrincipalStanding = &fakeStanding{answer: map[string]bool{alice.Name: true}}
	driven, err := api.DriveFleetOperation(ctx, op.Token, DefaultFleetCaps)
	require.NoError(t, err)
	require.Equal(t, 1, driven.Posted)
	db := api.RDB.DB(ctx)
	line := &lines[0]
	require.NoError(t, db.First(line, line.ID).Error)
	var revision DeviceConfigurationRevision
	require.NoError(t, db.Where("device_id = ? AND revision = ?", line.TargetId.Int64, line.PostedRevision.Int64).First(&revision).Error)
	require.NoError(t, api.ApplyDeviceConfigurationReport(ctx, "legacy", revision.Revision, revision.Digest, ConfigurationApplied, nil))
	_, err = api.ReconcileFleetLines(ctx, true)
	require.NoError(t, err)
	require.NoError(t, db.First(line, line.ID).Error)
	skipped, err := api.DriveFleetOperation(ctx, newer.Token, DefaultFleetCaps)
	require.NoError(t, err)
	type verdict struct {
		Protocol                     int32
		Started, Posting, Settlement string
		OtherSkipped                 bool
	}
	f6sResult(t, "protocol one creates, starts, drives and settles alongside a protocol two skip",
		verdict{1, "RUNNING", "POSTED", "CONFIRMED", true},
		verdict{op.DriverProtocol, started.Dispatch, line.Posting, line.Settlement.String, skipped != nil && *skipped == (FleetDriveResult{})})
}

func runningSnapshotPlanForTest(t *testing.T) (snapshotPlannerFixture, *FleetOperation, FleetOperationLine, FleetLease) {
	t.Helper()
	f := newSnapshotPlannerPG(t, 1, true)
	dev := seedConfiguredDevice(t, f.api, f.ctx, []ConfigurationKey{
		{Key: "site", ValueType: "STRING"}, {Key: "k", ValueType: "STRING"},
	})
	require.NoError(t, f.db.Model(&FleetTargetSnapshotMember{}).Where("snapshot_id = ?", f.snap.ID).Updates(map[string]any{
		"device_id": dev.ID, "device_incarnation": deviceIncarnationOf(dev.ID), "device_token": dev.Token,
	}).Error)
	op, err := f.plan(fleetSnapshotPlanHooks{})
	require.NoError(t, err)
	// Only fixture SQL can make this row look runnable. The real start door
	// refuses protocol 2. These checks isolate the background and direct fences.
	_, err = f.api.StartFleetOperation(f.ctx, op.Token, op.ContractDigest, alice)
	requireFleetCode(t, err, FleetCodeNewerThanServer)
	lease := FleetLease{Epoch: 7, Grantee: alice.Name, Deadline: time.Now().Add(time.Minute)}
	require.NoError(t, f.db.Model(op).Updates(map[string]any{
		"dispatch": FleetDispatchRunning, "execution_epoch": lease.Epoch, "grantee": lease.Grantee,
	}).Error)
	t.Cleanup(func() {
		// The old driver's abort path refuses this protocol. Remove the synthetic
		// running state so the fixture's dispatch hygiene check remains meaningful.
		require.NoError(t, f.db.Model(op).Update("dispatch", FleetDispatchAborted).Error)
	})
	return f, op, f.lines(op)[0], lease
}

func TestFleetPGSnapshotPlanDriverSkip(t *testing.T) {
	f, op, line, _ := runningSnapshotPlanForTest(t)
	standing := &fakeStanding{answer: map[string]bool{alice.Name: true}}
	f.api.PrincipalStanding = standing
	before, err := f.api.FleetOperationRuntimeOf(f.ctx, op)
	require.NoError(t, err)
	driven, err := f.api.DriveFleetOperation(f.ctx, op.Token, DefaultFleetCaps)
	require.NoError(t, err)
	after, err := f.api.FleetOperationRuntimeOf(f.ctx, op)
	require.NoError(t, err)
	require.NoError(t, f.db.First(&line, line.ID).Error)
	f6sResult(t, "protocol two skips the driver and standing check", true,
		*driven == (FleetDriveResult{}) && standing.asked == 0 && *before == *after && line.Posting == FleetPostingPlanned)
}

func TestFleetPGSnapshotPlanDirectPost(t *testing.T) {
	f, op, line, lease := runningSnapshotPlanForTest(t)
	post, err := f.api.PostFleetLine(f.ctx, op.ID, line.ID, lease)
	require.NoError(t, err)
	require.NoError(t, f.db.First(&line, line.ID).Error)
	f6sResult(t, "protocol two refuses direct posts", string(FleetPostFenceRefused)+"/PLANNED", string(post.Outcome)+"/"+line.Posting)
}

func TestFleetPGSnapshotPlanForegroundErasure(t *testing.T) {
	f, _, line, _ := runningSnapshotPlanForTest(t)
	deleted, err := f.api.DeleteDevice(f.ctx, line.TargetKey)
	require.NoError(t, err)
	require.True(t, deleted)
	require.NoError(t, f.db.First(&line, line.ID).Error)
	type verdict struct {
		Key, Posting, Code string
		Redacted           bool
		Prior              sql.NullString
	}
	f6sResult(t, "foreground erasure redacts protocol two", verdict{"", "SKIPPED", "TARGET_ERASED", true, sql.NullString{}},
		verdict{line.TargetKey, line.Posting, line.Code, line.RedactedAt.Valid, line.Prior})
}

// The v1.15.0 bulk worker's background selections, snapshotted as SQL with that build's
// SupportedDriverProtocol (1) bound as a literal (fleetDrivableScope). Never point these at the live helpers: a
// v1.15 pod overlapping a rolling upgrade runs exactly these, whatever this build's ceiling
// becomes. Sources: v1.15.0 model/fleet_protocol.go fleetDrivableScope,
// api_fleet_expiry_sweep.go fleetExpiryCandidates, api_fleet_driver_loop.go
// fleetDriverCandidates and api_fleet_operation_drive.go DriveFleetOperation.
func prevReleaseFleetSelections(db *gorm.DB, token string, now time.Time) (expiry, driver, drive []int64, err error) {
	ops := func() *gorm.DB {
		return db.Model(&FleetOperation{}).Where("driver_protocol >= 1 AND driver_protocol <= 1")
	}
	if err = ops().Where("(dispatch = ? AND expires_at IS NOT NULL AND expires_at <= ?) OR (dispatch = ? AND created_at <= ?)",
		FleetDispatchReady, now, FleetDispatchPlanning, now.Add(-ledger.PlanningAbandonedAfter)).
		Where("token = ?", token).Pluck("id", &expiry).Error; err != nil {
		return
	}
	if err = ops().Where("dispatch = ?", FleetDispatchRunning).Where("token = ?", token).Pluck("id", &driver).Error; err != nil {
		return
	}
	err = ops().Where("token = ? AND dispatch = ?", token, FleetDispatchRunning).Pluck("id", &drive).Error
	return
}

// A v1.15 bulk worker beside this release never selects a protocol-two row, in any state its
// background loops look for (abandoned PLANNING, expired READY, RUNNING), while the same
// selections still pick up a protocol-one config.set in those states (the positive control).
func TestFleetPGSnapshotPlanPrevReleaseWorker(t *testing.T) {
	f := newSnapshotPlannerPG(t, 2, true)
	openTheEngine(t)
	dev := seedConfiguredDevice(t, f.api, f.ctx, []ConfigurationKey{{Key: "k", ValueType: "STRING"}})
	legacy, _ := f6sOperation(t, f.api, f.ctx, "prev-release", []string{dev.Token})
	planned, err := f.plan(fleetSnapshotPlanHooks{})
	require.NoError(t, err)
	t.Cleanup(func() {
		for _, op := range []*FleetOperation{planned, legacy} {
			require.NoError(t, f.db.Model(op).Update("dispatch", FleetDispatchAborted).Error)
		}
	})
	now, err := fleetDBNow(f.db)
	require.NoError(t, err)
	old := now.Add(-2 * ledger.PlanningAbandonedAfter)
	states := []struct {
		name    string
		updates map[string]any
	}{
		{"abandoned planning", map[string]any{"dispatch": FleetDispatchPlanning, "created_at": old}},
		{"expired ready", map[string]any{"dispatch": FleetDispatchReady, "expires_at": old}},
		{"running", map[string]any{"dispatch": FleetDispatchRunning}},
	}
	type selected struct{ Expiry, Driver, Drive int }
	count := func(op *FleetOperation) selected {
		expiry, driver, drive, err := prevReleaseFleetSelections(f.db, op.Token, now)
		require.NoError(t, err)
		return selected{len(expiry), len(driver), len(drive)}
	}
	want := map[string]selected{"abandoned planning": {1, 0, 0}, "expired ready": {1, 0, 0}, "running": {0, 1, 1}}
	var got, control []string
	for _, s := range states {
		for _, op := range []*FleetOperation{planned, legacy} {
			require.NoError(t, f.db.Model(op).Updates(s.updates).Error)
		}
		got = append(got, fmt.Sprintf("%s=%v", s.name, count(planned)))
		control = append(control, fmt.Sprintf("%s=%v", s.name, count(legacy)))
	}
	var wantControl []string
	for _, s := range states {
		wantControl = append(wantControl, fmt.Sprintf("%s=%v", s.name, want[s.name]))
	}
	none := selected{}
	f6sResult(t, "the v1.15 worker selects protocol one in every background state",
		wantControl, control)
	f6sResult(t, "the v1.15 worker never selects protocol two",
		[]string{"abandoned planning=" + fmt.Sprint(none), "expired ready=" + fmt.Sprint(none), "running=" + fmt.Sprint(none)}, got)
	require.EqualValues(t, 2, planned.DriverProtocol)
	require.EqualValues(t, 1, legacy.DriverProtocol)
}
