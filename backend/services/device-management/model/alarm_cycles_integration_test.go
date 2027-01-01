// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/attrprotocol"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Only the companion knows the cycle ID, even for an old writer.
func TestAlarmCyclesPreserveSameTimestampReraises(t *testing.T) {
	api, ctx, _ := ownershipPgRig(t, 1)
	api.suppressAlarmEventKickForTest = true
	a := alarmOutboxSeed(t, api, ctx, "tied-raises")
	db := api.RDB.DB(ctx)
	current := func() string {
		t.Helper()
		var id string
		require.NoError(t, db.Raw(`SELECT current_cycle_id
			FROM "device-management".alarm_cycle_owners WHERE tenant_id = ? AND alarm_id = ?`, tenantOf(ctx), a.ID).Scan(&id).Error)
		return id
	}
	first := current()
	_, err := api.AcknowledgeAlarm(ctx, a.Token, nil)
	require.NoError(t, err)
	_, err = api.ClearAlarm(ctx, a.Token)
	require.NoError(t, err)
	require.Equal(t, first, current())
	res := db.Model(a).Where("state = ? AND contributor_version = ?", AlarmStateCleared, 0).
		Updates(map[string]any{
			"state": AlarmStateActive, "raised_time": a.RaisedTime, "contributor_version": 1,
			"cleared_time": nil, "acknowledged": false, "acknowledged_time": nil, "acknowledged_by": nil,
		})
	require.NoError(t, res.Error)
	require.EqualValues(t, 1, res.RowsAffected)
	second := current()
	if first == "" || second == "" || first == second {
		t.Fatalf("two raises at the same stored time must have distinct cycle IDs, got %q and %q", first, second)
	}
	var ids []string
	require.NoError(t, db.Raw(`SELECT cycle_id FROM "device-management".alarm_cycles
		WHERE tenant_id = ? AND alarm_id = ? AND raised_at = ?`, tenantOf(ctx), a.ID, a.RaisedTime).Scan(&ids).Error)
	require.ElementsMatch(t, []string{first, second}, ids)
	var kinds []string
	require.NoError(t, db.Raw(`SELECT kind FROM "device-management".alarm_cycle_milestones
		WHERE tenant_id = ? AND cycle_id = ?`, tenantOf(ctx), first).Scan(&kinds).Error)
	require.ElementsMatch(t, []string{"ACK", "CLEAR"}, kinds)
	require.ErrorContains(t, db.Exec(`UPDATE "device-management".alarm_cycles SET raised_at = now()
		WHERE tenant_id = ? AND cycle_id = ?`, tenantOf(ctx), first).Error, "alarm history cannot be rewritten")
	require.ErrorContains(t, db.Exec(`UPDATE "device-management".alarm_cycle_milestones SET occurred_at = now()
		WHERE tenant_id = ? AND cycle_id = ?`, tenantOf(ctx), first).Error, "alarm history cannot be rewritten")
}

// Force the trigger's INSERT to fail, then force a failure after enqueue.
// Neither half of the transition may survive the other half's failure.
func TestAlarmCyclesRollbackWithAlarmAndOutbox(t *testing.T) {
	api, ctx, _ := ownershipPgRig(t, 1)
	api.suppressAlarmEventKickForTest = true
	db := api.RDB.DB(ctx)
	a := alarmOutboxSeed(t, api, ctx, "rollback")
	require.NoError(t, db.Exec(`INSERT INTO "device-management".alarm_cycle_milestones
		(tenant_id, cycle_id, kind, occurred_at)
		SELECT tenant_id, current_cycle_id, 'ACK', now() FROM "device-management".alarm_cycle_owners
		WHERE tenant_id = ? AND alarm_id = ?`, tenantOf(ctx), a.ID).Error)
	_, err := api.AcknowledgeAlarm(ctx, a.Token, nil)
	require.True(t, rdb.IsUniqueViolation(err), "expected the duplicate ACK to abort the write, got %v", err)
	require.Empty(t, alarmOutboxRows(t, api, ctx))

	failure := errors.New("abort after enqueue")
	api.afterAlarmEventEnqueueForTest = func(tx *gorm.DB) error { return failure }
	_, err = api.ClearAlarm(ctx, a.Token)
	require.ErrorIs(t, err, failure)
	require.Empty(t, alarmOutboxRows(t, api, ctx))
	var stored Alarm
	require.NoError(t, db.First(&stored, a.ID).Error)
	require.False(t, stored.Acknowledged)
	require.False(t, stored.ClearedTime.Valid)
	require.Equal(t, string(AlarmStateActive), stored.State)
	var kinds []string
	require.NoError(t, db.Raw(`SELECT kind FROM "device-management".alarm_cycle_milestones
		WHERE tenant_id = ?`, tenantOf(ctx)).Scan(&kinds).Error)
	require.Equal(t, []string{"ACK"}, kinds)
}

// The first lookup sees the cleared cycle. Only the locked re-read sees the
// re-raise. The ACK must be attached to the latter, even with identical times.
func TestAlarmCyclesAcknowledgeLockedReraise(t *testing.T) {
	api, ctx, _ := ownershipPgRig(t, 1)
	api.suppressAlarmEventKickForTest = true
	a := alarmOutboxSeed(t, api, ctx, "race")
	_, err := api.ClearAlarm(ctx, a.Token)
	require.NoError(t, err)
	db := api.RDB.DB(ctx)
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	require.NoError(t, tx.Model(a).Updates(map[string]any{
		"state": AlarmStateActive, "cleared_time": nil, "contributor_version": 1,
	}).Error)
	done := make(chan error, 1)
	go func() {
		_, err := api.AcknowledgeAlarm(ctx, a.Token, nil)
		done <- err
	}()
	waitForBlockedBackend(t, db)
	require.NoError(t, tx.Commit().Error)
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("ACK did not finish after the re-raise committed")
	}
	var kinds []string
	require.NoError(t, db.Raw(`SELECT m.kind FROM "device-management".alarm_cycle_milestones m
		JOIN "device-management".alarm_cycle_owners a ON a.tenant_id = m.tenant_id AND a.current_cycle_id = m.cycle_id
		WHERE a.tenant_id = ? AND a.alarm_id = ?`, tenantOf(ctx), a.ID).Scan(&kinds).Error)
	require.Equal(t, []string{"ACK"}, kinds)
}

func TestAlarmCyclesContributorTransitionsAndCascade(t *testing.T) {
	r := newScopeAlarmRig(t)
	r.api.suppressAlarmEventKickForTest = true
	db := r.api.RDB.DB(r.operator)
	counts := func(starts, facts int) {
		t.Helper()
		var n int
		require.NoError(t, db.Raw(`SELECT count(*) FROM "device-management".alarm_cycles
			WHERE tenant_id = ?`, r.tenant).Scan(&n).Error)
		require.Equal(t, starts, n)
		require.NoError(t, db.Raw(`SELECT count(*) FROM "device-management".alarm_cycle_milestones
			WHERE tenant_id = ?`, r.tenant).Scan(&n).Error)
		require.Equal(t, facts, n)
	}
	r.resolve(t, "acme-pump", "hot", tsec(2))
	r.raise(t, "acme-pump", "hot", tsec(1))
	counts(0, 0)
	r.raise(t, "acme-pump", "hot", tsec(3))
	r.raise(t, "acme-pump", "hot", tsec(3))
	a := r.alarm(t, "hot")
	value := 101.0
	require.NoError(t, r.api.ApplyAlarmContributorEdge(core.WithTenant(t.Context(), r.tenant),
		a.OriginatorId, "hot", "temp", "rule-hot", AlarmEdgeRaised, "CRITICAL", &value, tsec(4), new(bool)))
	counts(1, 0)
	r.resolve(t, "acme-pump", "hot", tsec(5))
	r.resolve(t, "acme-pump", "hot", tsec(5))
	by := "operator"
	for range 2 {
		result, err := r.api.AcknowledgeAlarms(r.operator, []string{a.Token}, &by)
		require.NoError(t, err)
		require.Len(t, result.Acknowledged, 1)
	}
	counts(1, 2)
	var kinds []string
	require.NoError(t, db.Raw(`SELECT m.kind FROM "device-management".alarm_cycles c
		JOIN "device-management".alarm_cycle_milestones m USING (tenant_id, cycle_id)
		JOIN "device-management".alarms a ON a.tenant_id = c.tenant_id AND a.id = c.alarm_id
		WHERE c.tenant_id = ? AND c.scope_anchors = ARRAY['customer:acme'] AND c.severity = 'MAJOR'
		AND c.raised_at = ? AND c.position_derived IS FALSE
		AND ((m.kind = 'ACK' AND m.acknowledged_by = ? AND m.occurred_at = a.acknowledged_time)
		  OR (m.kind = 'CLEAR' AND m.occurred_at = ?))`, r.tenant, tsec(3), by, tsec(5)).Scan(&kinds).Error)
	require.ElementsMatch(t, []string{"CLEAR", "ACK"}, kinds)
	r.raise(t, "acme-pump", "hot", tsec(6))
	counts(2, 2)
	deleted, err := r.api.DeleteDevice(r.operator, "acme-pump")
	require.NoError(t, err)
	require.True(t, deleted)
	counts(2, 2)
	_, err = r.api.removeDetachedCycles(r.operator, alarmCycleBatch)
	require.NoError(t, err)
	counts(0, 0)
}

func TestAlarmCyclesUpgradeReplayAndTenantPurge(t *testing.T) {
	instance := fmt.Sprintf("dccycles%d", time.Now().UnixNano())
	migration := schema.NewAlarmCyclesSchema()
	prefix := slices.IndexFunc(schema.Migrations, func(m *gormigrate.Migration) bool { return m.ID == migration.ID })
	require.Positive(t, prefix)
	old := NewApi(postgresRdbManagerWithMigrations(t, instance, schema.Migrations[:prefix]))
	victim := core.WithTenant(t.Context(), "victim")
	legacy := alarmOutboxSeed(t, old, victim, "legacy")
	mgr := postgresRdbManagerWithMigrations(t, instance, schema.Migrations)
	sys := core.WithSystemContext(t.Context())
	db := mgr.Database.WithContext(sys)
	var unseeded bool
	require.NoError(t, db.Raw(`SELECT NOT EXISTS (SELECT FROM "device-management".alarm_cycle_owners
		WHERE tenant_id = ? AND alarm_id = ?)`, "victim", legacy.ID).Scan(&unseeded).Error)
	require.True(t, unseeded)
	old.suppressAlarmEventKickForTest = true
	for _, tenant := range []string{"victim", "other"} {
		ctx := core.WithTenant(t.Context(), tenant)
		a := alarmOutboxSeed(t, old, ctx, "post-upgrade")
		_, err := old.ClearAlarm(ctx, a.Token)
		require.NoError(t, err)
	}
	require.NoError(t, db.Exec(`DROP INDEX "device-management".idx_alarm_cycles_alarm`).Error)
	for range 2 {
		require.NoError(t, migration.Migrate(db))
	}
	var indexed bool
	require.NoError(t, db.Raw(`SELECT to_regclass('"device-management".idx_alarm_cycles_alarm') IS NOT NULL`).Scan(&indexed).Error)
	require.True(t, indexed)
	check := func(want ...string) {
		t.Helper()
		var tenants []string
		require.NoError(t, db.Raw(`SELECT tenant_id FROM "device-management".alarm_cycles`).Scan(&tenants).Error)
		require.ElementsMatch(t, want, tenants)
		var facts []string
		require.NoError(t, db.Raw(`SELECT tenant_id FROM "device-management".alarm_cycle_milestones`).Scan(&facts).Error)
		require.ElementsMatch(t, want, facts)
	}
	check("victim", "other")
	plan, err := tenantpurge.Classify(sys, mgr.Database)
	require.NoError(t, err)
	attrprotocol.RegisterPurge(plan)
	_, err = tenantpurge.Sweep(sys, mgr.Database, plan, "victim", time.Now(), nil)
	require.NoError(t, err)
	check("other")
}

// One transaction can end a cycle and start the next, and a delayed raise can carry a time
// before the first one. Identity, not time, separates the two.
func TestAlarmCyclesClearAndReraiseInOneTransaction(t *testing.T) {
	api, ctx, _ := ownershipPgRig(t, 1)
	api.suppressAlarmEventKickForTest = true
	a := alarmOutboxSeed(t, api, ctx, "backward")
	db := api.RDB.DB(ctx)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(a).Updates(map[string]any{"state": "CLEARED", "cleared_time": tsec(20)}).Error; err != nil {
			return err
		}
		return tx.Model(a).Updates(map[string]any{"state": "ACTIVE", "raised_time": tsec(5), "cleared_time": nil}).Error
	}))
	var got []struct {
		RaisedAt  time.Time
		ClearedAt *time.Time
		Live      bool
	}
	require.NoError(t, db.Raw(`SELECT c.raised_at, m.occurred_at AS cleared_at, c.cycle_id = o.current_cycle_id AS live
		FROM "device-management".alarm_cycles c
		JOIN "device-management".alarm_cycle_owners o ON o.tenant_id = c.tenant_id AND o.alarm_id = c.alarm_id
		LEFT JOIN "device-management".alarm_cycle_milestones m ON m.tenant_id = c.tenant_id AND m.cycle_id = c.cycle_id
		WHERE c.tenant_id = ? AND c.alarm_id = ? ORDER BY c.raised_at DESC`, tenantOf(ctx), a.ID).Scan(&got).Error)
	require.Len(t, got, 2)
	require.True(t, got[0].RaisedAt.Equal(tsec(10)))
	require.NotNil(t, got[0].ClearedAt)
	require.True(t, got[0].ClearedAt.Equal(tsec(20)))
	require.False(t, got[0].Live)
	require.True(t, got[1].RaisedAt.Equal(tsec(5)))
	require.Nil(t, got[1].ClearedAt)
	require.True(t, got[1].Live)
}

// Stop on the first concurrent build. This is the first instant a legacy
// writer can observe the cutover, even when startup never reaches the ledger.
func TestAlarmCyclesInterruptedCutoverAndReplay(t *testing.T) {
	migration := schema.NewAlarmCyclesSchema()
	prefix := slices.IndexFunc(schema.Migrations, func(m *gormigrate.Migration) bool { return m.ID == migration.ID })
	require.Positive(t, prefix)
	api := NewApi(postgresRdbManagerWithMigrations(t, fmt.Sprintf("dccut%d", time.Now().UnixNano()), schema.Migrations[:prefix]))
	api.suppressAlarmEventKickForTest = true
	ctx := core.WithTenant(t.Context(), "upgrade")
	db := api.RDB.DB(ctx)
	sys := api.RDB.Database.WithContext(core.WithSystemContext(t.Context()))
	closed := alarmOutboxSeed(t, api, ctx, "boundary")
	ack := alarmOutboxSeed(t, api, ctx, "ack")
	clear := alarmOutboxSeed(t, api, ctx, "clear")
	require.NoError(t, db.Model(closed).Updates(map[string]any{"state": "CLEARED", "cleared_time": tsec(20)}).Error)
	raise := func(a *Alarm) {
		t.Helper()
		res := db.Model(a).Updates(map[string]any{"state": "ACTIVE", "raised_time": tsec(30), "cleared_time": nil,
			"acknowledged": false, "acknowledged_time": nil, "acknowledged_by": nil})
		require.NoError(t, res.Error)
		require.EqualValues(t, 1, res.RowsAffected)
	}

	// An old open transaction must exhaust retries, not park later writers
	// until it ends. Count attempts rather than assuming a scheduler speed.
	blocker := db.Begin()
	defer blocker.Rollback()
	require.NoError(t, blocker.Exec(`LOCK TABLE "device-management".alarms IN ROW EXCLUSIVE MODE`).Error)
	attempts, cutovers := 0, 0
	interrupt := true
	stop := errors.New("stop before first index")
	require.NoError(t, sys.Callback().Raw().Before("gorm:raw").Register("test:cutover", func(tx *gorm.DB) {
		q := tx.Statement.SQL.String()
		if strings.Contains(q, `LOCK TABLE "device-management".alarms IN SHARE ROW EXCLUSIVE MODE`) {
			attempts++
		}
		if strings.Contains(q, "CREATE OR REPLACE TRIGGER record_alarm_cycle") {
			cutovers++
		}
		if interrupt && strings.Contains(q, "INDEX CONCURRENTLY") {
			raise(closed)
			_ = tx.AddError(stop)
		}
	}))
	bounded, cancel := context.WithTimeout(sys.Statement.Context, 8*time.Second)
	defer cancel()
	err := migration.Migrate(sys.WithContext(bounded))
	require.True(t, rdb.IsLockNotAvailable(err), "expected bounded DDL lock refusal, got %v", err)
	require.Greater(t, attempts, 1)
	require.NoError(t, blocker.Rollback().Error)
	require.ErrorIs(t, migration.Migrate(sys), stop)
	interrupt = false
	var starts []string
	require.NoError(t, db.Raw(`SELECT alarm_token FROM "device-management".alarm_cycles`).Scan(&starts).Error)
	require.ElementsMatch(t, []string{"boundary", "boundary"}, starts)
	// Cause a real failed concurrent build under the migration's index
	// name. Replay must repair the invalid entry before adding the FK.
	err = sys.Exec(`CREATE UNIQUE INDEX CONCURRENTLY uix_alarms_cycle_owner ON "device-management".alarms (tenant_id)`).Error
	require.True(t, rdb.IsUniqueViolation(err), "expected duplicate fixture tenant, got %v", err)
	for range 2 {
		require.NoError(t, migration.Migrate(sys))
	}
	require.Equal(t, 1, cutovers)
	require.NoError(t, sys.Callback().Raw().Remove("test:cutover"))
	_, err = api.AcknowledgeAlarm(ctx, ack.Token, nil)
	require.NoError(t, err)
	_, err = api.ClearAlarm(ctx, clear.Token)
	require.NoError(t, err)
	raise(clear)
	require.NoError(t, db.Raw(`SELECT alarm_token FROM "device-management".alarm_cycles`).Scan(&starts).Error)
	require.ElementsMatch(t, []string{"boundary", "boundary", "ack", "clear", "clear"}, starts)
	var facts []string
	require.NoError(t, db.Raw(`SELECT alarm_token || ':' || kind FROM "device-management".alarm_cycles
 JOIN "device-management".alarm_cycle_milestones USING (tenant_id,cycle_id) WHERE raised_at=?`, tsec(10)).Scan(&facts).Error)
	require.ElementsMatch(t, []string{"boundary:CLEAR", "ack:ACK", "clear:CLEAR"}, facts)
}

func TestAlarmCyclesWithholdLaterGeofenceAndEnforceTenant(t *testing.T) {
	r := newScopeAlarmRig(t)
	r.api.suppressAlarmEventKickForTest = true
	r.raise(t, "acme-pump", "mixed", tsec(2))
	a := r.alarm(t, "mixed")
	db := r.api.RDB.DB(r.operator)
	check := func(want bool) {
		t.Helper()
		var flags []bool
		require.NoError(t, db.Raw(`SELECT position_derived FROM "device-management".alarm_cycles WHERE tenant_id=? AND alarm_id=?`, r.tenant, a.ID).Scan(&flags).Error)
		require.Equal(t, []bool{want}, flags)
	}
	check(false)
	geo := true
	require.NoError(t, r.api.ApplyAlarmContributorEdge(core.WithTenant(t.Context(), r.tenant), a.OriginatorId,
		"mixed", "temp", "fence", AlarmEdgeRaised, "MAJOR", nil, tsec(4), &geo))
	check(true)
	require.ErrorContains(t, db.Exec(`UPDATE "device-management".alarm_cycles SET position_derived=false WHERE tenant_id=?`, r.tenant).Error, "cannot be rewritten")
	err := db.Exec(`INSERT INTO "device-management".alarm_cycles
 (tenant_id,cycle_id,alarm_id,alarm_token,originator_type,originator_id,alarm_key,metric_key,severity,raised_at)
 SELECT 'wrong',gen_random_uuid(),alarm_id,alarm_token,originator_type,originator_id,alarm_key,metric_key,severity,raised_at
 FROM "device-management".alarm_cycles WHERE tenant_id=?`, r.tenant).Error
	require.Equal(t, "23503", rdb.SQLState(err))
	err = db.Exec(`INSERT INTO "device-management".alarm_cycle_owners (tenant_id,alarm_id,live_alarm_id) VALUES ('wrong',?,?)`, a.ID, a.ID).Error
	require.Equal(t, "23503", rdb.SQLState(err))
}

// Keep the v1.18 SELECT * plans (including the operator's locked re-read)
// on one pgx connection. Even a single failed delivery can lose the raise
// if its resolve overtakes it before redelivery.
func TestAlarmCyclesWarmedUpgrade(t *testing.T) {
	instance := fmt.Sprintf("dcwarm%d", time.Now().UnixNano())
	prefix := slices.IndexFunc(schema.Migrations, func(m *gormigrate.Migration) bool {
		return m.ID == schema.NewAlarmCyclesSchema().ID
	})
	require.Positive(t, prefix)
	api := NewApi(postgresRdbManagerWithMigrations(t, instance, schema.Migrations[:prefix]))
	api.suppressAlarmEventKickForTest = true
	ctx, cancel := context.WithTimeout(core.WithTenant(t.Context(), "warm"), 30*time.Second)
	defer cancel()
	db := api.RDB.DB(ctx)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	pid := func() int {
		var p int
		require.NoError(t, db.Raw("SELECT pg_backend_pid()").Scan(&p).Error)
		return p
	}
	_, err = api.CreateDeviceType(ctx, &DeviceTypeCreateRequest{Token: "pump"})
	require.NoError(t, err)
	d, err := api.CreateDevice(ctx, &DeviceCreateRequest{Token: "one", DeviceTypeToken: "pump"})
	require.NoError(t, err)
	edge := func(key, kind string, at time.Time) error {
		return api.ApplyAlarmContributorEdge(ctx, d.ID, key, "temp", "rule", kind, "MAJOR", nil, at, new(bool))
	}
	require.NoError(t, edge("old", AlarmEdgeRaised, tsec(1)))
	a, err := api.alarmByOriginatorKey(ctx, "device", d.ID, "old")
	require.NoError(t, err)
	require.NotNil(t, a)
	locked := func(tx *gorm.DB) error {
		return tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&Alarm{}, a.ID).Error
	}
	require.NoError(t, db.Transaction(locked))
	var cached int
	require.NoError(t, db.Raw(`SELECT count(DISTINCT statement LIKE '%FOR UPDATE%') FROM pg_prepared_statements
		WHERE statement LIKE 'SELECT * FROM "device-management"."alarms" WHERE %'`).Scan(&cached).Error)
	require.Equal(t, 2, cached, "both SELECT * shapes must be warm")
	before := pid()
	postgresRdbManagerWithMigrations(t, instance, schema.Migrations)
	// Exercise both plans on their first reuse, even if one fails.
	raiseErr := edge("new", AlarmEdgeRaised, tsec(2))
	lockErr := db.Transaction(locked)
	require.Equal(t, before, pid())
	require.NoError(t, errors.Join(raiseErr, lockErr))
	for _, key := range []string{"old", "new"} {
		require.NoError(t, edge(key, AlarmEdgeResolved, tsec(3)))
		require.NoError(t, edge(key, AlarmEdgeRaised, tsec(4)))
	}
	var cycles []string
	require.NoError(t, db.Raw(`SELECT c.alarm_key || ':' || extract(epoch FROM c.raised_at)::int || ':' ||
        coalesce(extract(epoch FROM m.occurred_at)::int, 0)
        FROM "device-management".alarm_cycles c LEFT JOIN "device-management".alarm_cycle_milestones m
        USING (tenant_id, cycle_id) WHERE c.tenant_id = ? ORDER BY c.raised_at, c.alarm_key`, "warm").Scan(&cycles).Error)
	require.Equal(t, []string{"old:1:3", "new:2:3", "new:4:0", "old:4:0"}, cycles)
}

// A snapshot on unrelated data can hold up the last phase of a concurrent
// build. Observe that wait on the server, then outlast the DDL lock timeout.
func TestAlarmCyclesIndexWaitsForSnapshot(t *testing.T) {
	migration := schema.NewAlarmCyclesSchema()
	prefix := slices.IndexFunc(schema.Migrations, func(m *gormigrate.Migration) bool { return m.ID == migration.ID })
	require.Positive(t, prefix)
	mgr := postgresRdbManagerWithMigrations(t, fmt.Sprintf("dcsnap%d", time.Now().UnixNano()), schema.Migrations[:prefix])
	ctx, cancel := context.WithTimeout(core.WithSystemContext(t.Context()), 15*time.Second)
	defer cancel()
	db := mgr.Database.WithContext(ctx)
	var cutovers, builds int
	require.NoError(t, db.Callback().Raw().Before("gorm:raw").Register("test:index-retry", func(tx *gorm.DB) {
		q := tx.Statement.SQL.String()
		if strings.Contains(q, "CREATE OR REPLACE TRIGGER record_alarm_cycle") {
			cutovers++
		}
		if strings.Contains(q, "CREATE INDEX CONCURRENTLY IF NOT EXISTS idx_alarm_cycle_live ") {
			builds++
			if builds == 1 {
				_ = tx.AddError(&pgconn.PgError{Code: "55P03", Message: "retry the concurrent build"})
			}
		}
	}))
	done := make(chan error, 1)
	err := rdb.ReadSnapshotDB(ctx, db, rdb.SnapshotOptions{Timeout: 12 * time.Second}, func(tx *gorm.DB) error {
		var pid int
		if err := tx.Raw("SELECT pg_backend_pid()").Scan(&pid).Error; err != nil {
			return err
		}
		go func() { done <- migration.Migrate(db) }()
		var index uint
		waiting := func() bool {
			var oid uint
			err := db.Raw(`SELECT coalesce(max(index_relid::bigint), 0) FROM pg_stat_progress_create_index
				WHERE datname = current_database() AND phase = 'waiting for old snapshots' AND current_locker_pid = ?`, pid).Scan(&oid).Error
			if err != nil || oid == 0 {
				return false
			}
			if index == 0 {
				index = oid
			}
			return oid == index
		}
		require.Eventually(t, waiting, 8*time.Second, 25*time.Millisecond)
		time.Sleep(800 * time.Millisecond)
		require.True(t, waiting(), "the same concurrent index must still be waiting on our snapshot")
		return nil
	})
	require.NoError(t, err)
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	require.Equal(t, 1, cutovers)
	require.Equal(t, 2, builds, "only the injected failure should cause a retry")
}

func TestAlarmCyclesDirectDeleteActive(t *testing.T) {
	api, ctx, _ := ownershipPgRig(t, 1)
	api.suppressAlarmEventKickForTest = true
	db := api.RDB.DB(ctx)
	a := alarmOutboxSeed(t, api, ctx, "removed")
	res := db.Exec(`DELETE FROM "device-management".alarm_cycles WHERE tenant_id=? AND alarm_id=?`, tenantOf(ctx), a.ID)
	require.NoError(t, res.Error)
	require.EqualValues(t, 1, res.RowsAffected)
	var empty bool
	require.NoError(t, db.Raw(`SELECT current_cycle_id IS NULL FROM "device-management".alarm_cycle_owners
		WHERE tenant_id=? AND alarm_id=?`, tenantOf(ctx), a.ID).Scan(&empty).Error)
	require.True(t, empty)
	_, err := api.AcknowledgeAlarm(ctx, a.Token, nil)
	require.NoError(t, err)
	_, err = api.ClearAlarm(ctx, a.Token)
	require.NoError(t, err)
	n, err := api.backfillAlarmCycles(ctx, 1)
	require.NoError(t, err)
	require.Zero(t, n)
	require.NoError(t, db.Model(a).Updates(map[string]any{"state": "ACTIVE", "raised_time": tsec(20),
		"cleared_time": nil, "acknowledged": false, "acknowledged_time": nil}).Error)
	var raised []time.Time
	require.NoError(t, db.Raw(`SELECT raised_at FROM "device-management".alarm_cycles
		WHERE tenant_id=? AND alarm_id=?`, tenantOf(ctx), a.ID).Scan(&raised).Error)
	require.Len(t, raised, 1)
	require.True(t, raised[0].Equal(tsec(20)))
}

// The pre-assignment connection keeps writing through the original cycle
// triggers. Even a re-raise at the same time must start with no assignment.
func TestAlarmAssignmentOldWriterAndExpiry(t *testing.T) {
	instance := fmt.Sprintf("dcassign%d", time.Now().UnixNano())
	migration := schema.NewAlarmAssignmentChangesSchema()
	prefix := slices.IndexFunc(schema.Migrations, func(m *gormigrate.Migration) bool { return m.ID == migration.ID })
	require.Positive(t, prefix)
	old := NewApi(postgresRdbManagerWithMigrations(t, instance, schema.Migrations[:prefix]))
	old.suppressAlarmEventKickForTest = true
	ctx := core.WithTenant(t.Context(), "victim")
	a := alarmOutboxSeed(t, old, ctx, "legacy")
	mgr := postgresRdbManagerWithMigrations(t, instance, schema.Migrations)
	db := mgr.Database.WithContext(core.WithSystemContext(t.Context()))
	var cycle string
	require.NoError(t, db.Raw(`SELECT current_cycle_id FROM "device-management".alarm_cycle_owners
		WHERE tenant_id = 'victim' AND alarm_id = ?`, a.ID).Scan(&cycle).Error)
	const appendRow = `INSERT INTO "device-management".alarm_assignment_changes
		(tenant_id, cycle_id, revision, actor_membership_id, previous_membership_id, new_membership_id, changed_at)
		VALUES (?, ?, ?, 11, ?, ?, clock_timestamp())`
	require.Equal(t, "23503", rdb.SQLState(db.Exec(appendRow, "other", cycle, 1, nil, 11).Error))
	require.NoError(t, db.Exec(appendRow, "victim", cycle, 1, nil, 11).Error)
	require.True(t, rdb.IsUniqueViolation(db.Exec(appendRow, "victim", cycle, 1, nil, 12).Error))
	require.NoError(t, db.Exec(appendRow, "victim", cycle, 2, 11, 12).Error)
	require.NoError(t, db.Exec(appendRow, "victim", cycle, 3, 12, nil).Error)
	require.NoError(t, migration.Migrate(db))
	require.ErrorContains(t, db.Exec(`UPDATE "device-management".alarm_assignment_changes
		SET new_membership_id = 13 WHERE tenant_id = 'victim' AND cycle_id = ?`, cycle).Error, "alarm history cannot be rewritten")

	_, err := old.AcknowledgeAlarm(ctx, a.Token, nil)
	require.NoError(t, err)
	_, err = old.ClearAlarm(ctx, a.Token)
	require.NoError(t, err)
	require.NoError(t, old.RDB.DB(ctx).Model(a).Updates(map[string]any{
		"state": AlarmStateActive, "raised_time": a.RaisedTime, "cleared_time": nil,
		"acknowledged": false, "acknowledged_time": nil, "acknowledged_by": nil,
	}).Error)
	var current string
	require.NoError(t, db.Raw(`SELECT current_cycle_id FROM "device-management".alarm_cycle_owners
		WHERE tenant_id = 'victim' AND alarm_id = ?`, a.ID).Scan(&current).Error)
	require.NotEmpty(t, current)
	require.NotEqual(t, cycle, current)
	check := func(want ...string) {
		t.Helper()
		var ids []string
		require.NoError(t, db.Raw(`SELECT cycle_id FROM "device-management".alarm_assignment_changes
			WHERE tenant_id = 'victim'`).Scan(&ids).Error)
		require.ElementsMatch(t, want, ids)
	}
	check(cycle, cycle, cycle)
	require.NoError(t, db.Exec(appendRow, "victim", current, 1, nil, 12).Error)
	n, err := old.expireAlarmCycles(ctx, time.Now().Add(time.Hour), 1)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	check(current)
}
