// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build fleetpg

package model

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"sync"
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
	t.Run("wave-promotion", func(t *testing.T) {
		checkWavePromotion(t, newSnapshotPlannerPG(t, 6, true))
	})
	snapshotPlannerReplay(newSnapshotPlannerPG(t, 2, true), f6sResult)
}

func TestFleetPGSnapshotPlanCopyConcurrentReplay(t *testing.T) {
	checkSnapshotCopyConcurrentReplay(t, newSnapshotPlannerPG(t, 2003, true))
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

func TestFleetPGSnapshotPlanVerifiedErasure(t *testing.T) {
	checkSnapshotVerificationRestart(t, newSnapshotPlannerPG(t, 1003, true), "erasure", f6sResult)
}

func TestFleetPGSnapshotPlanVerifiedIdentity(t *testing.T) {
	checkSnapshotVerificationRestart(t, newSnapshotPlannerPG(t, 1003, true), "identity", f6sResult)
}

func TestFleetPGSnapshotPlanRefusals(t *testing.T) {
	// Positive control at the exact cap, in the real-Postgres planner suite.
	t.Run("copy-100k", func(t *testing.T) {
		checkSnapshotCopy100K(t, newLargeSnapshotPlannerPG(t, 100_000))
	})
	t.Run("refusals", func(t *testing.T) {
		f := newLargeSnapshotPlannerPG(t, 100_001)
		fleetTestStep(t, f.ctx, "check snapshot refusals", func(ctx context.Context) {
			f.ctx, f.db = ctx, f.api.RDB.DB(ctx)
			snapshotPlannerRefusals(f, f6sResult)
		})
	})
}

func newLargeSnapshotPlannerPG(t *testing.T, n int) snapshotPlannerFixture {
	t.Helper()
	ctx := attributeTestTenant("f6s")
	api := openF6SPostgres(t, ctx)
	var f snapshotPlannerFixture
	fleetTestStep(t, ctx, fmt.Sprintf("seed %d snapshot members", n), func(ctx context.Context) {
		f = seedSnapshotPlanner(t, api, ctx, n, true)
	})
	f.ctx, f.db = ctx, api.RDB.DB(ctx)
	return f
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
	openTheEngine(t)
	// Both queue orders must hold, but the planted-control harness reads exactly one evidence line
	// per run: the first order only fails the test (with an F6S line), the last one reports.
	for _, resumeFirst := range []bool{false, true} {
		t.Logf("F6S operation fence queue order: resume first=%t", resumeFirst)
		judge := snapshotPlannerJudge(func(t *testing.T, assertion string, expected, observed any) {
			t.Helper()
			if !reflect.DeepEqual(expected, observed) {
				t.Errorf("F6S order-check %s (resume first=%t)", assertion, resumeFirst)
			}
		})
		if resumeFirst {
			judge = f6sResult
		}
		checkSnapshotExpiryRace(t, resumeFirst, judge)
	}
}

func checkSnapshotExpiryRace(t *testing.T, resumeFirst bool, judge snapshotPlannerJudge) {
	t.Helper()
	f := newSnapshotPlannerPG(t, fleetSnapshotPlanChunk+3, true)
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
	tenant, _ := core.TenantFromContext(f.ctx)
	key := fleetOpKey(tenant, op.ID)
	pool, err := f.db.DB()
	require.NoError(t, err)
	observer, err := pool.Conn(f.ctx)
	require.NoError(t, err)
	defer observer.Close()

	type contenderKey struct{}
	type contender struct {
		name    string
		run     func(context.Context) error
		pid     chan int
		done    chan struct{}
		reached bool
		err     error
	}
	raw := f.db.Callback().Raw()
	const callback = "test:observe_operation_fence"
	require.NoError(t, raw.Before("gorm:raw").Register(callback, func(tx *gorm.DB) {
		w, _ := tx.Statement.Context.Value(contenderKey{}).(*contender)
		if w == nil || w.reached || tx.Statement.SQL.String() != "SELECT pg_advisory_xact_lock($1)" ||
			len(tx.Statement.Vars) != 1 || tx.Statement.Vars[0] != key {
			return
		}
		w.reached = true
		session := tx.Session(&gorm.Session{NewDB: true})
		// This fixture deliberately holds the key while it orders the queue.
		// Only this first fence wait uses the fixture's overall deadline.
		if tx.AddError(fleetSetLockTimeout(session, "0")) != nil {
			return
		}
		var pid int
		if tx.AddError(session.Raw("SELECT pg_backend_pid()").Row().Scan(&pid)) == nil {
			tx.Statement.Settings.Store(callback, true)
			w.pid <- pid
		}
	}))
	defer func() { require.NoError(t, raw.Remove(callback)) }()
	const restoreTimeout = "test:restore_operation_fence_timeout"
	require.NoError(t, raw.After("gorm:raw").Register(restoreTimeout, func(tx *gorm.DB) {
		if _, observed := tx.Statement.Settings.Load(callback); observed && tx.Error == nil {
			tx.AddError(fleetSetLockTimeout(tx.Session(&gorm.Session{NewDB: true}), fleetAdmissionLockTimeout))
		}
	}))
	defer func() { require.NoError(t, raw.Remove(restoreTimeout)) }()

	resume := &contender{name: "resume", run: func(ctx context.Context) error {
		worker := f
		worker.ctx = ctx
		_, err := worker.plan(fleetSnapshotPlanHooks{})
		return err
	}}
	expire := &contender{name: "expire", run: func(ctx context.Context) error {
		return f.api.expireFleetSnapshotPlan(ctx, op.ID)
	}}
	first, second := expire, resume
	if resumeFirst {
		first, second = resume, expire
	}

	var workers sync.WaitGroup
	defer workers.Wait()
	require.NoError(t, f.db.Transaction(func(tx *gorm.DB) error {
		if err := fleetLock(tx, key, false); err != nil {
			return err
		}
		for _, w := range []*contender{first, second} {
			w.pid, w.done = make(chan int, 1), make(chan struct{})
			workers.Go(func() {
				defer close(w.done)
				w.err = w.run(context.WithValue(f.ctx, contenderKey{}, w))
			})
			select {
			case pid := <-w.pid:
				if err := waitForSnapshotFence(f.ctx, observer, key, pid); err != nil {
					return fmt.Errorf("%s waiting for operation fence (pid %d): %w", w.name, pid, err)
				}
			case <-w.done:
				return fmt.Errorf("%s finished before reaching the operation fence: %v", w.name, w.err)
			case <-f.ctx.Done():
				return fmt.Errorf("%s reaching operation fence: %w", w.name, f.ctx.Err())
			}
		}
		return nil
	}))
	workers.Wait()
	require.NoError(t, expire.err)
	snapshotPlannerCheckExpiry(f, judge, resume.err, baseline)
}

func waitForSnapshotFence(ctx context.Context, observer *sql.Conn, key int64, pid int) error {
	const query = `SELECT EXISTS (SELECT 1 FROM pg_locks
		WHERE locktype = 'advisory' AND objsubid = 1 AND mode = 'ExclusiveLock' AND NOT granted
		AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
		AND classid::bigint = (($1::bigint >> 32) & 4294967295)
		AND objid::bigint = ($1::bigint & 4294967295) AND pid = $2)`
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		var waiting bool
		if err := observer.QueryRowContext(ctx, query, key, pid).Scan(&waiting); err != nil || waiting {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-tick.C:
		}
	}
}

func TestFleetPGSnapshotPlanAdmissionLastSlot(t *testing.T) {
	checkSnapshotLastSlot(t, newSnapshotPlannerPG(t, 2, true))
}

func TestFleetPGSnapshotPlanAdmissionAcrossSeal(t *testing.T) {
	checkSnapshotAdmissionAcrossSeal(t, newSnapshotPlannerPG(t, fleetSnapshotPlanChunk+1, true))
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
	// Compatibility must hold even after the report ages out of fast reconciliation.
	now, err := fleetDBNow(db)
	require.NoError(t, err)
	aged := db.Model(&DeviceConfigurationReport{}).Where("device_id = ? AND revision = ?", line.TargetId.Int64, revision.Revision).
		UpdateColumn("created_at", now.Add(-time.Minute))
	require.NoError(t, aged.Error)
	require.EqualValues(t, 1, aged.RowsAffected)
	_, err = api.ReconcileFleetLines(ctx, false)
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
	// A driver that reaches the plan may fail inside the wave scheduler rather than
	// post, so its error is part of the judged result, not a fixture failure.
	driven, driveErr := f.api.DriveFleetOperation(f.ctx, op.Token, DefaultFleetCaps)
	after, err := f.api.FleetOperationRuntimeOf(f.ctx, op)
	require.NoError(t, err)
	require.NoError(t, f.db.First(&line, line.ID).Error)
	f6sResult(t, "protocol two skips the driver and standing check", true,
		driveErr == nil && driven != nil && *driven == (FleetDriveResult{}) && standing.asked == 0 &&
			*before == *after && line.Posting == FleetPostingPlanned)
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
