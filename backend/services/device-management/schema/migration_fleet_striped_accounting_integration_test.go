// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package schema

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestFleetExecutionV2PostgresStripedAccounting(t *testing.T) {
	db := fleetExecutionV2Postgres(t)
	require.NoError(t, NewFleetTargetSnapshotsSchema().Migrate(db))
	require.NoError(t, NewFleetSnapshotPlanningSchema().Migrate(db))
	require.NoError(t, NewFleetExecutionV2Schema().Migrate(db))
	require.NoError(t, NewFleetScalePlanningSchema().Migrate(db))
	require.NoError(t, NewFleetPlanGenerationSchema().Migrate(db))
	// A protocol-2 explicit list already has lines at upgrade.
	old := strings.Replace(protocolInsert, "config.set", "facets.set", 1)
	require.NoError(t, db.Exec(fmt.Sprintf(old, "before", "2")).Error)
	require.NoError(t, insertLn(db, 1, 1, "NULL", "PLANNED"))
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	read := func() error {
		rows, err := db.Raw("SELECT * FROM fleet_operations WHERE id = ?", 1).Rows()
		if err != nil {
			return err
		}
		defer rows.Close()
		require.True(t, rows.Next())
		return rows.Err()
	}
	require.NoError(t, read())
	migrate := NewFleetStripedAccountingSchema().Migrate
	require.NoError(t, migrate(db))
	// Reuse the warm plan immediately after a committed mutation.
	require.NoError(t, db.Exec("UPDATE fleet_operations SET name='changed' WHERE id=1").Error)
	require.NoError(t, read())
	pool.SetMaxOpenConns(4)
	require.NoError(t, db.Exec(fmt.Sprintf(old, "after", "2")).Error)
	require.NoError(t, insertLn(db, 2, 1, "NULL", "PLANNED"))
	require.NoError(t, db.Exec("UPDATE fleet_operation_lines SET posting='POSTED'").Error)
	for _, id := range []int64{1, 2} {
		checkFleetExecutionV2Recount(t, db, id)
		require.EqualValues(t, 1, readFleetExecutionV2Counter(t, db, "acme", id).Buckets.Posted)
	}
	require.ErrorContains(t, db.Exec("INSERT INTO fleet_operation_formats VALUES ('acme',1)").Error, "invalid striped")
	require.NoError(t, db.Exec(`INSERT INTO fleet_operations
(tenant_id,token,kind,name,dispatch,request_digest,intent,target_kind,target_count,max_posts_per_second,
 eff_posts_per_second,settle_deadline_s,initiator,driver_protocol,contract_version,snapshot_id,planning_spec)
VALUES ('acme','striped','config.set','n','PLANNING','d','{}','SNAPSHOT',32,1,1,60,'u',2,2,1,'{}')`).Error)
	// Otherwise eligible, so only the runtime row can refuse it: a reservation that has
	// one is complete, and an old pod may already have planned from its legacy counters.
	require.NoError(t, db.Exec("INSERT INTO fleet_operation_runtime (tenant_id,operation_id) VALUES ('acme',3)").Error)
	require.ErrorContains(t, db.Exec("INSERT INTO fleet_operation_formats VALUES ('acme',3)").Error, "invalid striped")
	require.NoError(t, db.Exec("DELETE FROM fleet_operation_runtime WHERE operation_id=3").Error)
	require.NoError(t, db.Exec("INSERT INTO fleet_operation_formats VALUES ('acme',3)").Error)
	require.ErrorContains(t, db.Exec("UPDATE fleet_operation_formats SET operation_id=2").Error, "immutable")
	require.ErrorContains(t, db.Exec("DELETE FROM fleet_operation_formats").Error, "immutable")
	require.NoError(t, db.Exec("INSERT INTO fleet_operation_counters (tenant_id,operation_id) VALUES ('acme',3)").Error)
	require.NoError(t, db.Exec(`INSERT INTO fleet_operation_stripes (tenant_id,operation_id,stripe,wave_no)
SELECT 'acme',3,s,w FROM generate_series(0,15)s, generate_series(-1,1)w ORDER BY s,w`).Error)
	require.NoError(t, db.Exec(`INSERT INTO fleet_operation_waves (tenant_id,operation_id,wave_no,frozen_size)
VALUES ('acme',3,0,16),('acme',3,1,16)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO fleet_operation_lines (id,tenant_id,operation_id,ordinal,wave_no,posting)
SELECT 15+i,'acme',3,i,(i-1)/16,'PLANNED' FROM generate_series(1,32)i`).Error)
	check := func() { checkFleetRecount(t, db, 3, true) }
	check()
	require.NoError(t, db.Exec("UPDATE fleet_operation_counters SET plan_generation=1 WHERE operation_id=3").Error)
	require.NoError(t, db.Exec("UPDATE fleet_operations SET dispatch='READY' WHERE id=3").Error)
	require.NoError(t, db.Exec("UPDATE fleet_operation_lines SET target_key='corrected' WHERE id=16").Error)
	require.EqualValues(t, 2, readFleetExecutionV2Counter(t, db, "acme", 3).PlanGeneration)
	require.NoError(t, db.Exec("UPDATE fleet_operations SET dispatch='RUNNING' WHERE id=3").Error)
	// Hold a winning line CAS open. A different stripe in this wave can
	// commit independently. The matching stripe must be locked at both levels.
	first := db.Begin()
	require.NoError(t, first.Error)
	defer first.Rollback()
	require.NoError(t, first.Exec("UPDATE fleet_operation_lines SET posting='POSTED' WHERE id=16").Error)
	for _, wave := range []int{-1, 0} {
		err := db.Exec("SELECT 1 FROM fleet_operation_stripes WHERE operation_id=3 AND stripe=0 AND wave_no=? FOR UPDATE NOWAIT", wave).Error
		require.True(t, rdb.IsLockNotAvailable(err))
	}
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec("SET LOCAL lock_timeout='2s'").Error; err != nil {
			return err
		}
		return tx.Exec("UPDATE fleet_operation_lines SET posting='POSTED' WHERE id=17").Error
	}))
	require.NoError(t, first.Rollback().Error)
	check()
	for _, stmt := range []string{
		"UPDATE fleet_operation_lines SET posting='POSTED', settlement='AMBIGUOUS' WHERE id IN (16,18)",
		"UPDATE fleet_operation_lines SET code='TARGET_ERASED' WHERE id=18",
		"UPDATE fleet_operation_lines SET posting='REFUSED', refused_at_plan=(id=19) WHERE id IN (19,20)",
		"UPDATE fleet_operation_lines SET settlement='FAILED', wave_no=1 WHERE id=17",
		"UPDATE fleet_operation_lines SET posting='DISPATCHING' WHERE id=23",
		"UPDATE fleet_operation_lines SET posting='POSTING_UNKNOWN' WHERE id=24",
		"UPDATE fleet_operation_lines SET posting='SKIPPED' WHERE id=25",
		"UPDATE fleet_operation_lines SET posting='CANCELLED' WHERE id=26",
		"DELETE FROM fleet_operation_lines WHERE id=16",
		// 22 and 38 share a stripe, and from here a wave: equal changes must add up.
		"UPDATE fleet_operation_lines SET wave_no=0 WHERE id=38",
		"UPDATE fleet_operation_lines SET posting='CANCELLED' WHERE id IN (22,38)",
		"DELETE FROM fleet_operation_lines WHERE id IN (22,38)",
	} {
		require.NoError(t, db.Exec(stmt).Error)
		check()
	}
	require.NoError(t, migrate(db))
	check()
	gen := readFleetExecutionV2Counter(t, db, "acme", 3)
	require.EqualValues(t, 2, gen.PlanGeneration)
	require.Zero(t, gen.Buckets)
	for _, wave := range []int{-1, 0} {
		tx := db.Begin()
		require.NoError(t, tx.Exec("DELETE FROM fleet_operation_stripes WHERE operation_id=3 AND stripe=5 AND wave_no=?", wave).Error)
		require.NoError(t, tx.SavePoint("missing").Error)
		require.ErrorContains(t, tx.Exec("UPDATE fleet_operation_lines SET posting='POSTED' WHERE id=21").Error, "missing fleet accounting stripe")
		require.NoError(t, tx.RollbackTo("missing").Error)
		var posting string
		require.NoError(t, tx.Raw("SELECT posting FROM fleet_operation_lines WHERE id=21").Scan(&posting).Error)
		require.Equal(t, "PLANNED", posting)
		require.NoError(t, tx.Rollback().Error)
	}
	check()
	require.NoError(t, db.Exec("INSERT INTO fleet_operation_stripes (tenant_id,operation_id,stripe,wave_no) VALUES ('other',3,0,-1)").Error)
	// A finisher holds the header. Wait until this exact sweep is blocked
	// by it, then take the stripes. Deleting stripes first forms a cycle.
	ctx, cancel := context.WithTimeout(core.WithSystemContext(context.Background()), 30*time.Second)
	defer cancel()
	plan, err := tenantpurge.Classify(ctx, db)
	require.NoError(t, err)
	writer := db.WithContext(ctx).Begin()
	require.NoError(t, writer.Error)
	defer writer.Rollback()
	var holder int
	require.NoError(t, writer.Raw("SELECT pg_backend_pid() FROM fleet_operations WHERE id=3 FOR UPDATE").Scan(&holder).Error)
	pid := make(chan int, 1)
	done := make(chan error, 1)
	go func() {
		_, err := tenantpurge.Sweep(ctx, db, plan, "acme", time.Now(), func(tx *gorm.DB) error {
			var waiter int
			if err := tx.Raw("SELECT pg_backend_pid()").Scan(&waiter).Error; err != nil {
				return err
			}
			pid <- waiter
			return tx.Exec("SET LOCAL devicechain.attr_purge_tenant='acme'").Error
		})
		done <- err
	}()
	var waiter int
	select {
	case waiter = <-pid:
	case err := <-done:
		t.Fatalf("sweep ended early: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	require.Eventually(t, func() bool {
		var blocked bool
		return writer.Raw("SELECT ? = ANY(pg_blocking_pids(?))", holder, waiter).Scan(&blocked).Error == nil && blocked
	}, 10*time.Second, 10*time.Millisecond)
	require.NoError(t, writer.Exec("SELECT id FROM fleet_operation_lines WHERE operation_id=3 ORDER BY id FOR UPDATE").Error)
	require.NoError(t, writer.Exec("SELECT stripe FROM fleet_operation_stripes WHERE operation_id=3 ORDER BY stripe,wave_no FOR UPDATE").Error)
	require.NoError(t, writer.Commit().Error)
	require.NoError(t, <-done)
	var selectors int64
	require.NoError(t, db.Table("fleet_operation_formats").Count(&selectors).Error)
	require.Zero(t, selectors)
	var remaining []fleetStripedRow
	require.NoError(t, db.Find(&remaining).Error)
	require.Len(t, remaining, 1)
	require.Equal(t, "other", remaining[0].TenantId)
}
