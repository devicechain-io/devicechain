// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/attrprotocol"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// A planner takes lines and accounting first and the header last. Stop it just before the
// header update, let a purge of the tenant run into it, then let it finish. A purge that
// locks the header and then waits for what the planner holds deadlocks here.
//
// The planner is the real one. Without stripes its statements and their order are the ones
// v1.17 issues, so the legacy cases are also the overlap with a v1.17 pod.
func TestFleetExecutionV2PostgresPurgePlannerRace(t *testing.T) {
	mgr := driverPGManager(t)
	var paused atomic.Pointer[chan struct{}]
	reached := make(chan struct{}, 1)
	require.NoError(t, mgr.Database.Callback().Update().Before("gorm:update").Register("test:planner-header", func(tx *gorm.DB) {
		values, _ := tx.Statement.Dest.(map[string]any)
		if tx.Statement.Schema == nil || tx.Statement.Schema.Name != "FleetOperation" || values["dispatch"] == nil {
			return
		}
		if release := paused.Swap(nil); release != nil {
			reached <- struct{}{}
			<-*release
		}
	}))
	for _, striped := range []bool{false, true} {
		for _, step := range []string{"expire", "seal"} {
			t.Run(fmt.Sprintf("%s striped=%t", step, striped), func(t *testing.T) {
				armed(t)
				tenant := fmt.Sprintf("purge-%s-%t", step, striped)
				ctx, cancel := context.WithTimeout(core.WithTenant(context.Background(), tenant), time.Minute)
				defer cancel()
				f := seedSnapshotPlanner(t, NewApi(mgr), ctx, 3, true)
				if striped {
					activateStripedFixture(t, f.api)
				}
				plan := func() error { _, err := f.planForPurge(striped); return err }
				if step == "expire" {
					require.NoError(t, plan())
					op := f.op()
					requireStripedFormat(t, f, op, striped)
					require.Equal(t, FleetDispatchReady, op.Dispatch)
					require.NoError(t, f.db.Model(op).Update("expires_at", time.Now().Add(-time.Hour)).Error)
					plan = func() error {
						_, _, err := f.api.fleetSnapshotPlanStep(ctx, tenant, op.ID, nil, nil)
						return err
					}
				}

				release := make(chan struct{})
				paused.Store(&release)
				planned := make(chan error, 1)
				go func() { planned <- plan() }()
				select {
				case <-reached:
				case err := <-planned:
					t.Fatalf("the planner never reached its header update: %v", err)
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}

				sys := core.WithSystemContext(ctx)
				sweep, err := tenantpurge.Classify(sys, mgr.Database)
				require.NoError(t, err)
				attrprotocol.RegisterPurge(sweep)
				swept := make(chan error, 1)
				go func() {
					_, err := tenantpurge.Sweep(sys, mgr.Database, sweep, tenant, time.Now(), nil)
					swept <- err
				}()
				// Give the purge every chance to wait for the planner.
				for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
					var blocked bool
					require.NoError(t, mgr.Database.Raw(`SELECT EXISTS (SELECT FROM pg_stat_activity
WHERE datname = current_database() AND cardinality(pg_blocking_pids(pid)) > 0)`).Scan(&blocked).Error)
					if blocked {
						break
					}
				}
				close(release)
				plannerErr, sweepErr := <-planned, <-swept
				require.False(t, rdb.IsDeadlock(plannerErr), "planner: %v", plannerErr)
				require.NoError(t, sweepErr)
				if step == "expire" {
					require.NoError(t, plannerErr)
				}
				for _, table := range []string{"fleet_operations", "fleet_operation_lines", "fleet_operation_stripes", "fleet_operation_formats"} {
					var n int64
					require.NoError(t, mgr.Database.Raw(`SELECT count(*) FROM "device-management".`+table+" WHERE tenant_id = ?", tenant).Scan(&n).Error)
					require.Zero(t, n, table)
				}
			})
		}
	}
}

// planForPurge plans with the fixture's own API when stripes are wanted: they need its census.
func (f snapshotPlannerFixture) planForPurge(striped bool) (*FleetOperation, error) {
	if striped {
		f.req.ConfigSet = nil
		return f.api.planFleetSnapshot(f.ctx, f.snap.ID, f.req, "creator", snapshotPatchFixture(), fleetSnapshotPlanHooks{})
	}
	return f.plan(fleetSnapshotPlanHooks{})
}

// A v1.17 purge takes no fence of a bulk change. This stands in for one: it deletes this
// area's directly owned tables in the order the current catalog classifier gives, which is
// not a pinned copy of v1.17's own order. What the race needs, and what v1.17 also does, is
// lines and accounting before operations before snapshots. Stop it after the lines, let this
// release's expiry run into it, then let it finish.
func TestFleetExecutionV2PostgresOldPurgePlannerRace(t *testing.T) {
	armed(t)
	mgr := driverPGManager(t)
	ready := func(f snapshotPlannerFixture) error { _, err := f.planForPurge(false); return err }
	for _, tc := range []struct {
		name  string
		lines int
		after string
		plan  func(snapshotPlannerFixture) error
	}{
		{"ready", 3, "fleet_operation_lines", ready},
		// One page of two is copied.
		{"partial copy", fleetSnapshotPlanChunk, "fleet_operation_lines", func(f snapshotPlannerFixture) error {
			_, err := f.plan(fleetSnapshotPlanHooks{afterCommit: func() error { return errSnapshotTestInterrupted }})
			return err
		}},
		// Nothing is copied, so no line is contested and the runtime row is the first.
		{"empty copy", 0, "fleet_operation_runtime", func(f snapshotPlannerFixture) error {
			_, err := f.plan(fleetSnapshotPlanHooks{beforeCommit: func(*gorm.DB) error { return errSnapshotTestInterrupted }})
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tenant := "old-purge-" + strings.ReplaceAll(tc.name, " ", "-")
			ctx, cancel := context.WithTimeout(core.WithTenant(context.Background(), tenant), time.Minute)
			defer cancel()
			members := fleetSnapshotPlanChunk + 3
			dispatch := FleetDispatchPlanning
			if tc.name == "ready" {
				members, dispatch = 3, FleetDispatchReady
			}
			f := seedSnapshotPlanner(t, NewApi(mgr), ctx, members, true)
			if err := tc.plan(f); err != nil {
				require.ErrorIs(t, err, errSnapshotTestInterrupted)
			}
			op := f.op()
			require.Equal(t, dispatch, op.Dispatch)
			require.Len(t, f.lines(op), tc.lines)
			require.NoError(t, f.db.Model(op).Update("expires_at", time.Now().Add(-time.Hour)).Error)

			sys := core.WithSystemContext(ctx)
			plan, err := tenantpurge.Classify(sys, mgr.Database)
			require.NoError(t, err)
			attrprotocol.RegisterPurge(plan)
			purge := mgr.Database.WithContext(sys).Begin()
			require.NoError(t, purge.Error)
			defer purge.Rollback()
			require.NoError(t, plan.BeforeDelete(purge, tenant))
			var expired chan error
			deleted := make(map[string]int64)
			for _, e := range plan.Actionable() {
				if e.Class != tenantpurge.ClassDirect || e.Table.Schema != "device-management" {
					continue
				}
				out := purge.Exec(fmt.Sprintf(`DELETE FROM %q.%q WHERE %q = ?`, e.Table.Schema, e.Table.Name, e.Column), tenant)
				require.NoError(t, out.Error, e.Table.Name)
				deleted[e.Table.Name] = out.RowsAffected
				if e.Table.Name != tc.after {
					continue
				}
				expired = make(chan error, 1)
				go func() {
					_, _, err := f.api.fleetSnapshotPlanStep(ctx, tenant, op.ID, nil, nil)
					expired <- err
				}()
				if tc.lines > 0 {
					// It must give the page up while the purge still holds the lines.
					var fe *FleetOperationError
					select {
					case err := <-expired:
						require.ErrorAs(t, err, &fe)
						require.Equal(t, FleetCodeAdmissionBusy, fe.Code)
						expired <- nil
					case <-time.After(time.Second):
						t.Error("expiry waits for lines the purge holds")
					}
					continue
				}
				require.Eventually(t, func() bool {
					var blocked bool
					return purge.Raw(`SELECT EXISTS (SELECT FROM pg_locks
WHERE NOT granted AND pg_backend_pid() = ANY(pg_blocking_pids(pid)))`).Scan(&blocked).Error == nil && blocked
				}, 5*time.Second, 5*time.Millisecond)
			}
			require.NotNil(t, expired, "the purge never reached %s", tc.after)
			for table, n := range map[string]int{"fleet_operations": 1, "fleet_target_snapshots": 1, "fleet_operation_lines": tc.lines} {
				require.EqualValues(t, n, deleted[table], table)
			}
			require.NoError(t, purge.Commit().Error)
			require.False(t, rdb.IsDeadlock(<-expired))
			var events int64
			require.NoError(t, mgr.Database.Raw(`SELECT count(*) FROM "device-management".fleet_operation_events WHERE tenant_id = ?`, tenant).Scan(&events).Error)
			require.Zero(t, events, "expiry wrote for an erased bulk change")
		})
	}
}

// A page of a live copy holds its snapshot before it writes the header. If the tenant's
// fence is planted in between, the header write must read the fence again and be refused: a
// v1.17 purge may already have deleted the header and be waiting for the snapshot.
func TestFleetExecutionV2PostgresOldPurgeLiveCopyRace(t *testing.T) {
	armed(t)
	mgr := driverPGManager(t)
	const tenant = "old-purge-live-copy"
	ctx, cancel := context.WithTimeout(core.WithTenant(context.Background(), tenant), time.Minute)
	defer cancel()
	f := seedSnapshotPlanner(t, NewApi(mgr), ctx, fleetSnapshotPlanChunk+3, true)

	// Arm after the first page commits, and stop the second one once it holds the snapshot.
	var paused atomic.Bool
	reached, release := make(chan struct{}), make(chan struct{})
	require.NoError(t, mgr.Database.Callback().Query().After("gorm:query").Register("test:copy-snapshot", func(tx *gorm.DB) {
		_, locked := tx.Statement.Clauses["FOR"]
		if locked && tx.Statement.Schema != nil && tx.Statement.Schema.Name == "FleetTargetSnapshot" && paused.CompareAndSwap(true, false) {
			close(reached)
			<-release
		}
	}))
	planned := make(chan error, 1)
	go func() {
		_, err := f.plan(fleetSnapshotPlanHooks{afterCommit: func() error { paused.Store(true); return nil }})
		planned <- err
	}()
	select {
	case <-reached:
	case err := <-planned:
		t.Fatalf("the second page never locked its snapshot: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	op := f.op()
	require.Equal(t, FleetDispatchPlanning, op.Dispatch)
	require.EqualValues(t, fleetSnapshotPlanChunk, op.PlanningCopied.Int32)

	sys := core.WithSystemContext(ctx)
	now := time.Now().UTC().Truncate(time.Microsecond)
	require.NoError(t, mgr.Database.WithContext(sys).Create(&rdb.PurgedTenant{Token: tenant, Epoch: now, PlantedAt: now}).Error)
	purge := mgr.Database.WithContext(sys).Begin()
	require.NoError(t, purge.Error)
	defer purge.Rollback()
	var purgePID int
	require.NoError(t, purge.Raw("SELECT pg_backend_pid()").Scan(&purgePID).Error)
	for _, table := range []string{"fleet_operation_lines", "fleet_operations"} {
		out := purge.Exec(`DELETE FROM "device-management".`+table+` WHERE tenant_id = ?`, tenant)
		require.NoError(t, out.Error, table)
		require.NotZero(t, out.RowsAffected, table)
	}
	swept := make(chan error, 1)
	go func() {
		swept <- purge.Exec(`DELETE FROM "device-management".fleet_target_snapshots WHERE tenant_id = ?`, tenant).Error
	}()
	waits := assert.Eventually(t, func() bool {
		var blocked bool
		err := mgr.Database.Raw("SELECT cardinality(pg_blocking_pids(?)) > 0", purgePID).Scan(&blocked).Error
		return err == nil && blocked
	}, 5*time.Second, 5*time.Millisecond, "the purge does not wait for the copy's snapshot")
	close(release)
	plannerErr, sweepErr := <-planned, <-swept
	require.True(t, waits)
	require.NoError(t, sweepErr, "purge")
	require.ErrorIs(t, plannerErr, rdb.ErrTenantPurged)
	require.NoError(t, purge.Commit().Error)
}

// With the tenant's erasure fence planted, expiry must not touch its bulk changes at all:
// each pass would otherwise hold fences and line locks in the purge's way.
func TestFleetExecutionV2PostgresExpiryStopsAtTheTenantFence(t *testing.T) {
	armed(t)
	mgr := driverPGManager(t)
	const tenant = "fenced-expiry"
	ctx, cancel := context.WithTimeout(core.WithTenant(context.Background(), tenant), time.Minute)
	defer cancel()
	f := seedSnapshotPlanner(t, NewApi(mgr), ctx, 3, true)
	_, err := f.planForPurge(false)
	require.NoError(t, err)
	op := f.op()
	require.NoError(t, f.db.Model(op).Update("expires_at", time.Now().Add(-time.Hour)).Error)
	sys := core.WithSystemContext(ctx)
	now := time.Now().UTC().Truncate(time.Microsecond)
	require.NoError(t, mgr.Database.WithContext(sys).Create(&rdb.PurgedTenant{Token: tenant, Epoch: now, PlantedAt: now}).Error)

	var touched atomic.Int64
	count := func(tx *gorm.DB) {
		if tx.Statement.Schema != nil && strings.HasPrefix(tx.Statement.Schema.Name, "FleetOperation") {
			touched.Add(1)
		}
	}
	require.NoError(t, mgr.Database.Callback().Query().Before("gorm:query").Register("test:fenced-read", count))
	require.NoError(t, mgr.Database.Callback().Delete().Before("gorm:delete").Register("test:fenced-delete", count))

	plan, err := tenantpurge.Classify(sys, mgr.Database)
	require.NoError(t, err)
	attrprotocol.RegisterPurge(plan)
	expire := func() error {
		if _, _, err := f.api.fleetSnapshotPlanStep(ctx, tenant, op.ID, nil, nil); !errors.Is(err, rdb.ErrTenantPurged) {
			return fmt.Errorf("a planner page of a fenced tenant: %v", err)
		}
		n, err := f.api.ExpireFleetOperations(ctx)
		if err == nil && n != 0 {
			err = fmt.Errorf("expired %d operations of a fenced tenant", n)
		}
		return err
	}
	require.NoError(t, expire())
	stop, stopped := make(chan struct{}), make(chan error, 1)
	go func() {
		for {
			select {
			case <-stop:
				stopped <- nil
				return
			default:
			}
			if err := expire(); err != nil {
				stopped <- err
				return
			}
		}
	}()
	_, sweepErr := tenantpurge.Sweep(sys, mgr.Database, plan, tenant, now, nil)
	close(stop)
	require.NoError(t, <-stopped)
	require.NoError(t, sweepErr)
	require.Zero(t, touched.Load(), "expiry read or deleted a fenced tenant's bulk change")
	var left int64
	require.NoError(t, mgr.Database.Raw(`SELECT count(*) FROM "device-management".fleet_operations WHERE tenant_id = ?`, tenant).Scan(&left).Error)
	require.Zero(t, left)
}
