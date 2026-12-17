// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package schema

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func fleetPurgePostgres(t *testing.T) (*gorm.DB, context.Context, *tenantpurge.Plan) {
	t.Helper()
	db := fleetExecutionV2Postgres(t)
	require.NoError(t, NewFleetTargetSnapshotsSchema().Migrate(db))
	require.NoError(t, NewFleetSnapshotPlanningSchema().Migrate(db))
	require.NoError(t, NewFleetExecutionV2Schema().Migrate(db))
	require.NoError(t, NewFleetScalePlanningSchema().Migrate(db))
	require.NoError(t, NewFleetPlanGenerationSchema().Migrate(db))
	ctx, cancel := context.WithTimeout(core.WithSystemContext(context.Background()), 30*time.Second)
	t.Cleanup(cancel)
	plan, err := tenantpurge.Classify(ctx, db)
	require.NoError(t, err)
	plan.BeforeDelete = func(tx *gorm.DB, _ string) error {
		return tx.Exec("SET LOCAL devicechain.attr_purge_tenant='acme'").Error
	}
	return db, ctx, plan
}

// requireRowLock checks whether another session has one row locked, without waiting for it.
func requireRowLock(t *testing.T, db *gorm.DB, want bool, query string) {
	t.Helper()
	var found int
	err := db.Raw(query + " FOR UPDATE NOWAIT").Scan(&found).Error
	if want {
		require.True(t, rdb.IsLockNotAvailable(err), "%s: want it locked, got %v", query, err)
		return
	}
	require.NoError(t, err, query)
	require.Equal(t, 1, found, query)
}

// The upgrade must not wait for the posting path, nor make it wait.
func TestFleetExecutionV2PostgresStripedMigrationTakesNoLineLock(t *testing.T) {
	db, ctx, _ := fleetPurgePostgres(t)
	require.NoError(t, db.Exec(fmt.Sprintf(protocolInsert, "live", "2")).Error)
	require.NoError(t, insertLn(db, 1, 1, "NULL", "PLANNED"))
	writer := db.WithContext(ctx).Begin()
	require.NoError(t, writer.Error)
	defer writer.Rollback()
	require.NoError(t, writer.Exec("UPDATE fleet_operation_lines SET posting='POSTED' WHERE id=1").Error)
	pool, err := db.DB()
	require.NoError(t, err)
	conn, err := pool.Conn(ctx)
	require.NoError(t, err)
	defer conn.Close()
	migrator := db.Session(&gorm.Session{Context: ctx, NewDB: true})
	migrator.Statement.ConnPool = conn
	require.NoError(t, migrator.Exec("SET lock_timeout='1s'").Error)
	require.NoError(t, NewFleetStripedAccountingSchema().Migrate(migrator))
	require.NoError(t, migrator.Exec("RESET lock_timeout").Error)
	require.NoError(t, writer.Exec("UPDATE fleet_operation_lines SET posting='PLANNED' WHERE id=1").Error)
	require.NoError(t, writer.Commit().Error)
	checkFleetExecutionV2Recount(t, db, 1)
}

// Settlement locks lines in ID order, then accounting, and never the header. The purge
// must take every line the same way before it deletes anything at all.
func TestFleetExecutionV2PostgresPurgeLocksLinesInOrder(t *testing.T) {
	db, ctx, plan := fleetPurgePostgres(t)
	require.NoError(t, NewFleetStripedAccountingSchema().Migrate(db))
	require.NoError(t, db.Exec(fmt.Sprintf(protocolInsert, "settling", "2")).Error)
	require.NoError(t, db.Exec(`INSERT INTO fleet_operation_contracts
(tenant_id,operation_id,version,digest,body,approval_kind,policy_version,proposed_by) VALUES ('acme',1,1,'d','{}','k',1,'u')`).Error)
	// Physical order is the reverse of ID order, so a scan cannot look ordered by luck.
	require.NoError(t, db.Exec(`INSERT INTO fleet_operation_lines (id,tenant_id,operation_id,ordinal,posting)
SELECT i,'acme',1,i,'PLANNED' FROM generate_series(5,1,-1)i`).Error)

	settle := db.WithContext(ctx).Begin()
	require.NoError(t, settle.Error)
	defer settle.Rollback()
	require.NoError(t, settle.Exec("SELECT id FROM fleet_operation_lines WHERE id=3 FOR UPDATE").Error)
	done := make(chan error, 1)
	go func() {
		_, err := tenantpurge.Sweep(ctx, db, plan, "acme", time.Now(), nil)
		done <- err
	}()
	require.Eventually(t, func() bool {
		var blocked bool
		return settle.Raw(`SELECT EXISTS (SELECT FROM pg_locks
WHERE NOT granted AND pg_backend_pid() = ANY(pg_blocking_pids(pid)))`).Scan(&blocked).Error == nil && blocked
	}, 10*time.Second, 10*time.Millisecond)

	line := func(id int) string { return fmt.Sprintf("SELECT 1 FROM fleet_operation_lines WHERE id=%d", id) }
	requireRowLock(t, db, true, "SELECT 1 FROM fleet_operations WHERE id=1")
	for id, locked := range map[int]bool{1: true, 2: true, 4: false, 5: false} {
		requireRowLock(t, db, locked, line(id))
	}
	// The contract sorts before the lines: the first row a purge without the prelock deletes.
	requireRowLock(t, db, false, "SELECT 1 FROM fleet_operation_contracts WHERE operation_id=1")

	// The settlement page goes on up the IDs and then writes accounting and an event.
	require.NoError(t, settle.Exec("SELECT id FROM fleet_operation_lines WHERE id>3 ORDER BY id FOR UPDATE").Error)
	require.NoError(t, settle.Exec("UPDATE fleet_operation_lines SET posting='POSTED', settlement='CONFIRMED' WHERE id>=3").Error)
	require.NoError(t, settle.Exec("INSERT INTO fleet_operation_events (tenant_id,operation_id,at,kind) VALUES ('acme',1,now(),'VERDICT')").Error)
	require.NoError(t, settle.Commit().Error)
	require.NoError(t, <-done)
	requireNoFleetRows(t, db)
}

func requireNoFleetRows(t *testing.T, db *gorm.DB) {
	t.Helper()
	for _, table := range []string{"fleet_operations", "fleet_operation_lines", "fleet_operation_events", "fleet_operation_contracts"} {
		var n int64
		require.NoError(t, db.Table(table).Where("tenant_id = 'acme'").Count(&n).Error)
		require.Zero(t, n, table)
	}
}

// A purge that finds a planner holding a fence gives everything back and tries again. So
// does one that finds a bulk change it has not fenced under the headers it just locked.
func TestFleetExecutionV2PostgresPurgeRetriesForPlanners(t *testing.T) {
	db, ctx, plan := fleetPurgePostgres(t)
	require.NoError(t, NewFleetStripedAccountingSchema().Migrate(db))
	for _, token := range []string{"first", "second"} {
		require.NoError(t, db.Exec(fmt.Sprintf(protocolInsert, token, "2")).Error)
	}
	require.NoError(t, db.Exec("UPDATE fleet_operations SET dispatch='PLANNING' WHERE id=1").Error)
	planner := db.WithContext(ctx).Begin()
	require.NoError(t, planner.Error)
	defer planner.Rollback()
	require.NoError(t, planner.Exec("SELECT pg_advisory_xact_lock(?)", rdb.FleetOperationLockKey("acme", 2)).Error)

	attempts, prepared := make(chan struct{}, 100), 0
	mark := plan.BeforeDelete
	plan.BeforeDelete = func(tx *gorm.DB, tenant string) error {
		prepared++
		if prepared == 1 {
			// A reservation lands between the fences and the header locks.
			if err := db.Exec(fmt.Sprintf(protocolInsert, "straddler", "2")).Error; err != nil {
				return err
			}
		}
		return mark(tx, tenant)
	}
	done := make(chan error, 1)
	go func() {
		_, err := tenantpurge.Sweep(ctx, db, plan, "acme", time.Now(), func(*gorm.DB) error {
			attempts <- struct{}{}
			return nil
		})
		done <- err
	}()
	for range 3 {
		select {
		case <-attempts:
		case err := <-done:
			t.Fatalf("the sweep ended while a planner held a fence: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	// Between attempts nothing is held, the first operation's fence included.
	require.Eventually(t, func() bool {
		free := false
		return db.Transaction(func(tx *gorm.DB) error {
			return tx.Raw("SELECT pg_try_advisory_xact_lock(?)", rdb.FleetOperationLockKey("acme", 1)).Scan(&free).Error
		}) == nil && free
	}, 5*time.Second, 5*time.Millisecond)
	requireRowLock(t, db, false, "SELECT 1 FROM fleet_operations WHERE id=1")
	require.NoError(t, planner.Commit().Error)
	require.NoError(t, <-done)
	require.Equal(t, 2, prepared, "one attempt met the straddler, the next fenced it")
	requireNoFleetRows(t, db)
}
