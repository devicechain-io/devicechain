// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/rdb/rdbtest"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Immutable standing answers are safe to share between concurrent replicas.
type driverStanding struct{}

func (driverStanding) PrincipalStanding(context.Context, []string, []string) (map[string]bool, error) {
	return map[string]bool{alice.Name: true}, nil
}

// Loop discovery is deliberately cross-tenant. Give these tests their own instance database
// so fixtures left by unrelated integration tests cannot enter the effect-invocation log.
func driverPGManager(t *testing.T) *rdb.RdbManager {
	t.Helper()
	base := newPostgresRdbManager(t)
	instance := fmt.Sprintf("dcloop%d", time.Now().UnixNano())
	cfg := base.InstanceConfig.Configuration
	require.NoError(t, rdbtest.EnsureDatabase(context.Background(), cfg["hostname"].(string), cfg["port"].(int),
		cfg["username"].(string), cfg["password"].(string), instance, ""))
	mgr := &rdb.RdbManager{Microservice: &core.Microservice{InstanceId: instance, FunctionalArea: "device-management"},
		Migrations: schema.Migrations, InstanceConfig: base.InstanceConfig, MicroserviceConfig: base.MicroserviceConfig}
	require.NoError(t, mgr.ExecuteInitialize(context.Background()))
	t.Cleanup(func() {
		checkFleetTestDispatching(t, mgr.Database)
		pool, err := mgr.Database.DB()
		require.NoError(t, err)
		require.NoError(t, pool.Close())
		require.NoError(t, base.Database.Exec(`DROP DATABASE "`+instance+`" WITH (FORCE)`).Error)
	})
	return mgr
}

func driverPGOperation(t *testing.T, api *Api, tenant string, n int) (context.Context, *FleetOperation) {
	t.Helper()
	ctx := core.WithTenant(context.Background(), tenant)
	d := seedConfiguredDevice(t, api, ctx, []ConfigurationKey{{Key: "k", ValueType: "STRING"}})
	tokens := []string{d.Token}
	for i := 1; i < n; i++ {
		dev, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: fmt.Sprintf("loop%d", i), DeviceTypeToken: "sensor"})
		require.NoError(t, err)
		tokens = append(tokens, dev.Token)
	}
	value, rate := "loop-value", int32(50)
	op, err := api.CreateFleetOperation(ctx, &FleetOperationCreateRequest{
		Token:        "loop",
		Name:         "loop",
		Kind:         FleetKindConfigSet,
		DeviceTokens: tokens,
		ConfigSet:    &FleetConfigSetIntent{Key: "k", ValueType: "STRING", Value: &value},
		Safety:       FleetSafetyRequest{MaxPostsPerSecond: &rate},
	}, "creator")
	require.NoError(t, err)
	cleanupFleetTestOperation(t, api, ctx, op.Token)
	op, err = api.StartFleetOperation(ctx, op.Token, op.ContractDigest, alice)
	require.NoError(t, err)
	return ctx, op
}

func runDriverReplicas(t *testing.T, apis []*Api, ctx context.Context, done func() bool) {
	t.Helper()
	ctx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup
	for _, api := range apis {
		wg.Add(1)
		go func(api *Api) {
			defer wg.Done()
			tick := time.NewTicker(time.Second)
			defer tick.Stop()
			for {
				if err := api.RunFleetDriver(ctx); err != nil && ctx.Err() == nil {
					t.Errorf("driver pass: %v", err)
				}
				select {
				case <-ctx.Done():
					return
				case <-tick.C:
				}
			}
		}(api)
	}
	defer wg.Wait()
	defer cancel()
	require.Eventually(t, done, 4*time.Minute, 100*time.Millisecond)
}

type driverReplicaKey struct{}

// logCommittedEffects installs a test-only AFTER trigger that appends one row per committed attribute
// generation bump. A rolled-back effect leaves no row, so the log holds exactly the committed effects.
func logCommittedEffects(t *testing.T, mgr *rdb.RdbManager) *gorm.DB {
	t.Helper()
	sys := mgr.Database.WithContext(core.WithSystemContext(context.Background()))
	require.NoError(t, sys.Exec(`CREATE TABLE "device-management".test_committed_effects (device_id bigint NOT NULL)`).Error)
	require.NoError(t, sys.Exec(`CREATE FUNCTION "device-management".test_log_effect() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  INSERT INTO "device-management".test_committed_effects (device_id) VALUES (NEW.device_id);
  RETURN NEW;
END $$`).Error)
	require.NoError(t, sys.Exec(`CREATE TRIGGER test_log_effect AFTER INSERT OR UPDATE ON "device-management".entity_attribute_generations
FOR EACH ROW EXECUTE FUNCTION "device-management".test_log_effect()`).Error)
	return sys
}

// requireOneCommittedEffectPerLine judges exactly-once by what COMMITTED: every line's device has
// exactly one logged effect.
func requireOneCommittedEffectPerLine(t *testing.T, sys *gorm.DB, opID uint, lines int) {
	t.Helper()
	type effects struct {
		DeviceID int64
		N        int64
	}
	var perDevice []effects
	require.NoError(t, sys.Raw(`SELECT device_id, count(*) AS n FROM "device-management".test_committed_effects
WHERE device_id IN (SELECT target_id FROM "device-management".fleet_operation_lines WHERE operation_id = ?)
GROUP BY device_id`, opID).Scan(&perDevice).Error)
	require.Len(t, perDevice, lines, "every line's effect committed")
	for _, e := range perDevice {
		require.Equal(t, int64(1), e.N, "device %d has more than one committed effect", e.DeviceID)
	}
}

func TestFleetDriverPostgresThreeReplicasExactlyOnce2000(t *testing.T) {
	for _, crash := range []bool{false, true} {
		t.Run(fmt.Sprintf("crash=%t", crash), func(t *testing.T) {
			openTheEngine(t)
			mgr := driverPGManager(t)
			apis := []*Api{NewApi(mgr), NewApi(mgr), NewApi(mgr)}
			for _, api := range apis {
				api.PrincipalStanding = driverStanding{}
			}
			tenant := fmt.Sprintf("driver%d", time.Now().UnixNano())
			tenantCtx, op := driverPGOperation(t, apis[0], tenant, 2000)
			sys := logCommittedEffects(t, mgr)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			killedCtx, kill := context.WithCancel(context.WithValue(ctx, driverReplicaKey{}, true))
			defer kill()
			var killed atomic.Bool
			crashed := make(chan struct{})
			var invocations atomic.Int64
			fleetEffectHook = func() { invocations.Add(1) }
			fleetPostHook = func(stage string, tx *gorm.DB) {
				if crash && stage == "claim" && tx.Statement.Context.Value(driverReplicaKey{}) == true && killed.CompareAndSwap(false, true) {
					kill()
					close(crashed)
				}
			}
			defer func() { fleetEffectHook, fleetPostHook = nil, nil }()
			// The cancelled replica has its own loop lifetime. The other two continue after its death.
			var victim sync.WaitGroup
			victim.Add(1)
			go func() {
				defer victim.Done()
				for killedCtx.Err() == nil {
					_ = apis[0].RunFleetDriver(killedCtx)
					select {
					case <-killedCtx.Done():
					case <-time.After(time.Second):
					}
				}
			}()
			defer func() { kill(); victim.Wait() }()
			if crash {
				select {
				case <-crashed:
				case <-time.After(30 * time.Second):
					t.Fatal("victim never reached the claim hook")
				}
			}
			runDriverReplicas(t, apis[1:], ctx, func() bool {
				var cur FleetOperation
				return mgr.DB(tenantCtx).First(&cur, op.ID).Error == nil && cur.Dispatch == FleetDispatchDispatched
			})
			kill()
			victim.Wait()
			if crash {
				require.True(t, killed.Load(), "a replica must actually die at claim")
			}
			// Attempts are not the oracle: a post whose lease lapses at commit (a loaded host) rolls its
			// effect back and is legitimately attempted again. What committed is judged below.
			require.GreaterOrEqual(t, invocations.Load(), int64(2000))
			requireOneCommittedEffectPerLine(t, sys, op.ID, 2000)
			var posted int64
			require.NoError(t, mgr.DB(tenantCtx).Model(&FleetOperationLine{}).
				Where("operation_id = ? AND posting = ?", op.ID, FleetPostingPosted).Count(&posted).Error)
			require.Equal(t, int64(2000), posted)
			// Committed effect log: one revision per targeted device, including after the rollback at claim.
			var counts []int64
			require.NoError(t, mgr.DB(tenantCtx).Model(&DeviceConfigurationRevision{}).
				Select("count(*)").Where("device_id IN (?)", mgr.DB(tenantCtx).Model(&FleetOperationLine{}).
				Select("target_id").Where("operation_id = ?", op.ID)).Group("device_id").Scan(&counts).Error)
			require.Len(t, counts, 2000)
			for _, count := range counts {
				require.Equal(t, int64(1), count)
			}
		})
	}
}

// Fairness is judged by post ORDER, never by wall-clock ratios on a shared runner. Both
// operations run at 50 posts/s, so a fair driver interleaves them window by window and B's
// 100 lines are all posted while A has posted about as many. A starved B would post only
// after A's 400 lines. The bound allows A two extra pacing windows (lost turns under
// replica contention), far below what starvation produces.
func TestFleetDriverPostgresTenantBInterleavesWithTenantA(t *testing.T) {
	for _, scale := range []bool{false, true} {
		for _, reverse := range []bool{false, true} {
			t.Run(fmt.Sprintf("scale=%t/reverse=%t", scale, reverse), func(t *testing.T) {
				checkFleetDriverFairness(t, scale, reverse)
			})
		}
	}
}

func checkFleetDriverFairness(t *testing.T, scale, reverse bool) {
	openTheEngine(t)
	original := DefaultFleetCaps
	t.Cleanup(func() { DefaultFleetCaps = original })
	DefaultFleetCaps.InstancePostsPerSecond = 50
	mgr := driverPGManager(t)
	apis := []*Api{NewApi(mgr), NewApi(mgr)}
	for _, api := range apis {
		api.PrincipalStanding = driverStanding{}
	}
	for _, api := range apis {
		api.fleetDriver.scale = scale
	}
	const perWindow, bLines = 50, 100
	first, second := "a", "b"
	if reverse {
		first, second = second, first
	}
	suffix := time.Now().UnixNano()
	actx, a := driverPGOperation(t, apis[0], fmt.Sprintf("%s%d", first, suffix), 400)
	bctx, b := driverPGOperation(t, apis[0], fmt.Sprintf("%s%d", second, suffix), bLines)
	runDriverReplicas(t, apis, context.Background(), func() bool {
		var cur FleetOperation
		return mgr.DB(bctx).First(&cur, b.ID).Error == nil && cur.Dispatch == FleetDispatchDispatched
	})
	var bLast time.Time
	require.NoError(t, mgr.DB(bctx).Model(&FleetOperationLine{}).Where("operation_id = ? AND posting = ?", b.ID, FleetPostingPosted).
		Select("max(posted_at)").Row().Scan(&bLast))
	var bPosted, aBefore int64
	require.NoError(t, mgr.DB(bctx).Model(&FleetOperationLine{}).Where("operation_id = ? AND posting = ?", b.ID, FleetPostingPosted).Count(&bPosted).Error)
	require.EqualValues(t, bLines, bPosted)
	require.NoError(t, mgr.DB(actx).Model(&FleetOperationLine{}).
		Where("operation_id = ? AND posting = ? AND posted_at <= ?", a.ID, FleetPostingPosted, bLast).Count(&aBefore).Error)
	require.Positive(t, aBefore, "tenant A must make progress before B finishes")
	var windows int64
	require.NoError(t, mgr.DB(actx).Raw("SELECT count(*) FROM fleet_scale_pace_windows WHERE scope = 'instance' AND issued > 0").Row().Scan(&windows))
	require.Equal(t, scale, windows == 1)
	require.LessOrEqual(t, aBefore, int64(bLines+2*perWindow), "tenant A posted %d lines before tenant B's last", aBefore)
}

func TestFleetDriverPostgresDependencyPauseUsesDatabaseClock(t *testing.T) {
	p := newPostPG(t, "v1")
	p.api.PrincipalStanding = driverStanding{}
	// Deliberately wrong local clock: shared-time decisions must ignore it.
	previous := fleetClock
	fleetClock = func() time.Time { return time.Now().Add(-72 * time.Hour) }
	defer func() { fleetClock = previous }()
	db := p.api.RDB.DB(p.ctx)
	require.NoError(t, db.Model(&FleetOperationLine{}).Where("operation_id = ?", p.op.ID).
		Updates(map[string]any{"attempts": 20, "last_error_code": "CONNECTION_LOST", "next_attempt_at": gorm.Expr("clock_timestamp() + interval '1 hour'")}).Error)
	require.NoError(t, db.Model(&FleetOperationRuntime{}).Where("operation_id = ?", p.op.ID).
		Updates(map[string]any{"hold_code": "POST_ERROR", "hold_since": gorm.Expr("clock_timestamp() - interval '24 hours'")}).Error)
	// The clock runs from the later of the hold and the epoch's start: a hold older than the epoch is not its own.
	require.NoError(t, db.Model(&FleetOperation{}).Where("id = ?", p.op.ID).
		Update("state_changed_at", gorm.Expr("clock_timestamp() - interval '23 hours'")).Error)
	r, err := p.api.DriveFleetOperation(p.ctx, p.op.Token, DefaultFleetCaps)
	require.NoError(t, err)
	require.Empty(t, r.Paused, "a resumed epoch gets its own 24 hours")
	require.NoError(t, db.Model(&FleetOperation{}).Where("id = ?", p.op.ID).
		Update("state_changed_at", gorm.Expr("clock_timestamp() - interval '24 hours'")).Error)
	r, err = p.api.DriveFleetOperation(p.ctx, p.op.Token, DefaultFleetCaps)
	require.NoError(t, err)
	require.Equal(t, "DEPENDENCY_UNAVAILABLE", r.Paused)
}

// The exactly-once oracle above counts effect ATTEMPTS, and on a 2,000-line run the replicas rarely
// work the same line at once. This test forces them onto one line, and judges by what COMMITTED.
//
//   - Contention, by construction: every other line is parked in the future, so each replica's pass
//     selects the same head line. Replica A parks holding its device lock, B parks after reading the
//     line as PLANNED, and C runs a whole pass meanwhile: its try-lock misses, so the line must carry
//     DEVICE_BUSY. A then commits, and B takes the lock with a stale PLANNED read in hand.
//   - Oracle: a test-only AFTER trigger appends one row per committed generation bump. A rolled-back
//     effect leaves no row, so the log is exactly the committed effects: one per line, never two.
//   - The remaining lines are then drained by all three replicas with each effect slowed, so windows
//     of posts overlap as they did before the forced line existed.
//
// Negative control (run by hand when this oracle or the claim changes): in PostFleetLine, drop the
// PLANNED re-check under the device lock and the claim's `posting = PLANNED` predicate, keeping the
// check on the unlocked read. B then commits a second effect on the head line, and
// requireOneCommittedEffectPerLine fails on it.
func TestFleetDriverPostgresContendedReplicasCommitOneEffectPerLine(t *testing.T) {
	const lines = 200
	openTheEngine(t)
	mgr := driverPGManager(t)
	apis := []*Api{NewApi(mgr), NewApi(mgr), NewApi(mgr)}
	for _, api := range apis {
		api.PrincipalStanding = driverStanding{}
	}
	tenant := fmt.Sprintf("contend%d", time.Now().UnixNano())
	tenantCtx, op := driverPGOperation(t, apis[0], tenant, lines)
	sys := logCommittedEffects(t, mgr)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	db := mgr.DB(tenantCtx)
	var head FleetOperationLine
	require.NoError(t, db.Where("operation_id = ?", op.ID).Order("ordinal").First(&head).Error)
	// A single due line costs each pass one permit, leaving room in the same window for all three.
	otherLines := func() *gorm.DB {
		return db.Model(&FleetOperationLine{}).Where("operation_id = ? AND id <> ?", op.ID, head.ID)
	}
	parked := otherLines().Update("next_attempt_at", gorm.Expr("clock_timestamp() + interval '1 hour'"))
	require.NoError(t, parked.Error)
	require.EqualValues(t, lines-1, parked.RowsAffected)
	contendFleetDriverLine(t, ctx, apis, db, head.ID)
	require.NoError(t, otherLines().Update("next_attempt_at", nil).Error)
	fleetEffectHook = func() { time.Sleep(100 * time.Millisecond) }
	defer func() { fleetEffectHook = nil }()

	runDriverReplicas(t, apis, ctx, func() bool {
		var cur FleetOperation
		return db.First(&cur, op.ID).Error == nil && cur.Dispatch == FleetDispatchDispatched
	})

	var posted int64
	require.NoError(t, db.Model(&FleetOperationLine{}).
		Where("operation_id = ? AND posting = ?", op.ID, FleetPostingPosted).Count(&posted).Error)
	require.Equal(t, int64(lines), posted)
	requireOneCommittedEffectPerLine(t, sys, op.ID, lines)
}

func contendFleetDriverLine(t *testing.T, ctx context.Context, apis []*Api, db *gorm.DB, lineID uint) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	var passes sync.WaitGroup
	defer func() {
		cancel()
		passes.Wait()
		fleetPostHook = nil
	}()

	aLocked, releaseA := make(chan struct{}), make(chan struct{})
	bRead, releaseB := make(chan struct{}), make(chan struct{})
	var bLocked atomic.Bool
	park := func(ctx context.Context, reached, release chan struct{}) {
		select {
		case <-reached: // the posting transaction may retry
		default:
			close(reached)
		}
		select {
		case <-release:
		case <-ctx.Done():
		}
	}
	fleetPostHook = func(stage string, tx *gorm.DB) {
		if tx == nil {
			return
		}
		postCtx := tx.Statement.Context
		switch postCtx.Value(driverReplicaKey{}) {
		case "A":
			if stage == "locked" {
				park(postCtx, aLocked, releaseA)
			}
		case "B":
			switch stage {
			case "read":
				park(postCtx, bRead, releaseB)
			case "locked":
				bLocked.Store(true)
			}
		}
	}
	start := func(api *Api, replica string) <-chan error {
		done := make(chan error, 1)
		passes.Add(1)
		go func() {
			defer passes.Done()
			done <- api.RunFleetDriver(context.WithValue(ctx, driverReplicaKey{}, replica))
		}()
		return done
	}
	await := func(reached <-chan struct{}, done <-chan error, stage string) {
		t.Helper()
		select {
		case <-reached:
		case err := <-done:
			t.Fatalf("driver pass returned before %s (error: %v)", stage, err)
		case <-ctx.Done():
			t.Fatalf("waiting for %s: %v", stage, ctx.Err())
		}
	}
	readLine := func() FleetOperationLine {
		t.Helper()
		var line FleetOperationLine
		require.NoError(t, db.First(&line, lineID).Error)
		return line
	}

	aDone := start(apis[0], "A")
	await(aLocked, aDone, "replica A to lock the line")
	bDone := start(apis[1], "B")
	await(bRead, bDone, "replica B to read the PLANNED line")

	// C records a try-lock miss while A holds the device lock and B still has its PLANNED read.
	require.NoError(t, apis[2].RunFleetDriver(ctx))
	require.Equal(t, "DEVICE_BUSY", readLine().LastErrorCode, "replica C must contend on the same line")
	close(releaseA)
	require.NoError(t, <-aDone)
	require.Equal(t, FleetPostingPosted, readLine().Posting, "replica A must commit before B takes the lock")
	close(releaseB)
	require.NoError(t, <-bDone)
	require.True(t, bLocked.Load(), "replica B must acquire the device lock after its stale read")
}
