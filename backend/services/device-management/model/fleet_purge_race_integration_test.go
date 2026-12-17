// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/attrprotocol"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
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

// During the upgrade a v1.17 purge can still meet this release's planner. It takes no
// fence and deletes lines before headers, the order the planner also follows. A planner
// that locked its header when it read it would deadlock with that purge.
func TestFleetExecutionV2PostgresOldPurgePlannerRace(t *testing.T) {
	armed(t)
	mgr := driverPGManager(t)
	const tenant = "old-purge"
	ctx, cancel := context.WithTimeout(core.WithTenant(context.Background(), tenant), time.Minute)
	defer cancel()
	f := seedSnapshotPlanner(t, NewApi(mgr), ctx, 3, true)
	op, err := f.planForPurge(false)
	require.NoError(t, err)
	require.NoError(t, f.db.Model(op).Update("expires_at", time.Now().Add(-time.Hour)).Error)

	var armedHook atomic.Bool
	reached, release := make(chan struct{}), make(chan struct{})
	armedHook.Store(true)
	// The planner reads its runtime row straight after its header.
	require.NoError(t, mgr.Database.Callback().Query().Before("gorm:query").Register("test:planner-read", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*FleetOperationRuntime); ok && armedHook.CompareAndSwap(true, false) {
			close(reached)
			<-release
		}
	}))
	planned := make(chan error, 1)
	go func() {
		_, _, err := f.api.fleetSnapshotPlanStep(ctx, tenant, op.ID, nil, nil)
		planned <- err
	}()
	select {
	case <-reached:
	case err := <-planned:
		t.Fatalf("the planner never read its header: %v", err)
	}
	purge := mgr.Database.WithContext(core.WithSystemContext(ctx)).Begin()
	require.NoError(t, purge.Error)
	defer purge.Rollback()
	require.NoError(t, attrprotocol.Mark(purge))
	require.NoError(t, purge.Exec("SELECT set_config(?, ?, true)", attrprotocol.PurgeTenantSetting, tenant).Error)
	require.NoError(t, purge.Exec(`DELETE FROM "device-management".fleet_operation_lines WHERE tenant_id = ?`, tenant).Error)
	close(release)
	require.Eventually(t, func() bool {
		var blocked bool
		return purge.Raw(`SELECT EXISTS (SELECT FROM pg_locks
WHERE NOT granted AND pg_backend_pid() = ANY(pg_blocking_pids(pid)))`).Scan(&blocked).Error == nil && blocked
	}, 5*time.Second, 5*time.Millisecond)
	require.NoError(t, purge.Exec(`DELETE FROM "device-management".fleet_operations WHERE tenant_id = ?`, tenant).Error)
	require.NoError(t, purge.Commit().Error)
	require.False(t, rdb.IsDeadlock(<-planned))
}
