// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package model

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/attrprotocol"
	"github.com/devicechain-io/dc-microservice/auth"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/tenantpurge"
	gormigrate "github.com/go-gormigrate/gormigrate/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Keep the pre-upgrade writer connected while a second manager migrates.
func TestAlarmCyclesResumeUnderLiveWriter(t *testing.T) {
	instance := fmt.Sprintf("dcresume%d", time.Now().UnixNano())
	prefix := slices.IndexFunc(schema.Migrations, func(m *gormigrate.Migration) bool {
		return m.ID == schema.NewAlarmCyclesSchema().ID
	})
	require.Positive(t, prefix)
	old := NewApi(postgresRdbManagerWithMigrations(t, instance, schema.Migrations[:prefix]))
	old.suppressAlarmEventKickForTest = true
	ctx := core.WithTenant(t.Context(), "legacy")
	other := core.WithTenant(t.Context(), "other")
	db := old.RDB.DB(ctx)
	closed := alarmOutboxSeed(t, old, ctx, "closed")
	require.NoError(t, db.Model(closed).Updates(map[string]any{
		"state": "CLEARED", "raised_time": tsec(20), "cleared_time": tsec(30),
		"scope_anchors": "{customer:old}", "position_derived": true,
		"acknowledged": true, "acknowledged_by": "original", "acknowledged_time": tsec(25),
	}).Error)
	active := alarmOutboxSeed(t, old, ctx, "active")
	ack := alarmOutboxSeed(t, old, ctx, "ack")
	escalated := alarmOutboxSeed(t, old, ctx, "escalated")
	clearFirst := alarmOutboxSeed(t, old, ctx, "clear-first")
	stored := alarmOutboxSeed(t, old, ctx, "stored")
	require.NoError(t, db.Model(stored).Updates(map[string]any{
		"state": "CLEARED", "cleared_time": tsec(12), "acknowledged": true, "acknowledged_time": tsec(11),
	}).Error)
	tomb := alarmOutboxSeed(t, old, ctx, "resolve-first")
	require.NoError(t, db.Model(tomb).Updates(map[string]any{"state": "CLEARED", "cleared_time": tomb.RaisedTime}).Error)
	alarmOutboxSeed(t, old, other, "untouched")
	api := NewApi(postgresRdbManagerWithMigrations(t, instance, schema.Migrations))
	writer := db.Begin()
	require.NoError(t, writer.Error)
	defer writer.Rollback()
	require.NoError(t, writer.Model(closed).Updates(map[string]any{
		"state": "ACTIVE", "scope_anchors": nil, "raised_time": tsec(40), "cleared_time": nil,
		"acknowledged": false, "acknowledged_time": nil, "acknowledged_by": nil,
	}).Error)
	var starts int
	require.NoError(t, writer.Raw(`SELECT count(*) FROM "device-management".alarm_cycles WHERE alarm_id=? AND tenant_id=?`, closed.ID, "legacy").Scan(&starts).Error)
	require.Equal(t, 2, starts, "live re-raise must preserve the surviving cycle before replacing it")
	// The locked first key must not stall the batch or hide the next key.
	batch := func(want int64) {
		t.Helper()
		bounded, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		n, err := api.backfillAlarmCycles(bounded, 1)
		require.NoError(t, err)
		require.Equal(t, want, n)
	}
	batch(1)
	var seeded []uint
	require.NoError(t, db.Raw(`SELECT alarm_id FROM "device-management".alarm_cycles`).Scan(&seeded).Error)
	require.Equal(t, []uint{active.ID}, seeded)
	require.NoError(t, writer.Commit().Error)
	_, err := old.AcknowledgeAlarm(ctx, ack.Token, nil)
	require.NoError(t, err)
	_, err = old.ClearAlarm(ctx, clearFirst.Token)
	require.NoError(t, err)
	require.NoError(t, db.Model(escalated).Update("severity", "CRITICAL").Error)
	var original string
	require.NoError(t, db.Raw(`SELECT severity FROM "device-management".alarm_cycles
		WHERE tenant_id=? AND alarm_id=?`, tenantOf(ctx), escalated.ID).Scan(&original).Error)
	require.Equal(t, "MAJOR", original)
	api = NewApi(api.RDB)
	// Replay during a partial fill must leave completed markers alone.
	sys := core.WithSystemContext(t.Context())
	for range 2 {
		require.NoError(t, schema.NewAlarmCyclesSchema().Migrate(api.RDB.Database.WithContext(sys)))
	}
	batch(1)
	batch(1) // Consume the ambiguous tombstone without creating history.
	batch(0)
	require.NoError(t, db.Raw(`SELECT alarm_id FROM "device-management".alarm_cycles`).Scan(&seeded).Error)
	require.ElementsMatch(t, []uint{closed.ID, closed.ID, active.ID, ack.ID, escalated.ID, clearFirst.ID, stored.ID}, seeded)
	var facts []string
	require.NoError(t, db.Raw(`SELECT c.alarm_token || ':' || m.kind FROM "device-management".alarm_cycles c
        JOIN "device-management".alarm_cycle_milestones m USING (tenant_id,cycle_id)
        JOIN "device-management".alarms a ON a.id=c.alarm_id AND a.tenant_id=c.tenant_id
        JOIN "device-management".alarm_cycle_owners o ON o.alarm_id=a.id AND o.tenant_id=a.tenant_id
        WHERE (c.alarm_id=? AND c.raised_at=? AND c.scope_anchors=ARRAY['customer:old'] AND c.position_derived
          AND c.cycle_id<>o.current_cycle_id AND ((m.kind='ACK' AND m.acknowledged_by='original' AND m.occurred_at=?)
            OR (m.kind='CLEAR' AND m.occurred_at=?)))
        OR (c.cycle_id=o.current_cycle_id AND m.occurred_at=CASE m.kind WHEN 'ACK' THEN a.acknowledged_time ELSE a.cleared_time END)`,
		closed.ID, tsec(20), tsec(25), tsec(30)).Scan(&facts).Error)
	require.ElementsMatch(t, []string{"closed:ACK", "closed:CLEAR", "ack:ACK", "clear-first:CLEAR", "stored:ACK", "stored:CLEAR"}, facts)
	require.Empty(t, alarmOutboxRows(t, api, other))
	n, err := api.backfillAlarmCycles(other, 1)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	plan, err := tenantpurge.Classify(sys, api.RDB.Database)
	require.NoError(t, err)
	attrprotocol.RegisterPurge(plan)
	_, err = tenantpurge.Sweep(sys, api.RDB.Database, plan, "legacy", time.Now(), nil)
	require.NoError(t, err)
	var left []string
	require.NoError(t, db.Raw(`SELECT tenant_id FROM "device-management".alarm_cycles UNION ALL
        SELECT tenant_id FROM "device-management".alarm_cycle_milestones`).Scan(&left).Error)
	require.Equal(t, []string{"other"}, left)
}

func TestAlarmCyclesRetentionAndLateACK(t *testing.T) {
	api := NewApi(postgresRdbManagerWithMigrations(t, fmt.Sprintf("dcexpire%d", time.Now().UnixNano()), schema.Migrations))
	ctx := core.WithTenant(t.Context(), "retained")
	api.suppressAlarmEventKickForTest = true
	db := api.RDB.DB(ctx)
	cutoff := tsec(50)
	closeAt := func(ctx context.Context, key string, at time.Time) *Alarm {
		a := alarmOutboxSeed(t, api, ctx, key)
		require.NoError(t, api.RDB.DB(ctx).Model(a).Updates(map[string]any{"state": "CLEARED", "cleared_time": at}).Error)
		return a
	}
	late := closeAt(ctx, "late", tsec(20))
	next := closeAt(ctx, "next", tsec(30))
	_, err := api.AcknowledgeAlarm(ctx, next.Token, nil)
	require.NoError(t, err)
	edge := closeAt(ctx, "edge", cutoff)
	open := alarmOutboxSeed(t, api, ctx, "open")
	require.NoError(t, db.Model(open).Updates(map[string]any{"acknowledged": true, "acknowledged_time": tsec(15)}).Error)
	foreign := closeAt(core.WithTenant(t.Context(), "elsewhere"), "other", tsec(20))
	prune := func(want int64) {
		t.Helper()
		n, err := api.expireAlarmCycles(ctx, cutoff, 1)
		require.NoError(t, err)
		require.Equal(t, want, n)
	}
	// A simultaneous replica holding the oldest parent must be skipped.
	blocker := db.Begin()
	require.NoError(t, blocker.Error)
	defer blocker.Rollback()
	require.NoError(t, blocker.Exec(`SELECT 1 FROM "device-management".alarm_cycles WHERE tenant_id=? AND alarm_id=? FOR UPDATE`, tenantOf(ctx), late.ID).Error)
	owner := db.Begin()
	require.NoError(t, owner.Error)
	defer owner.Rollback()
	require.NoError(t, owner.Exec(`SELECT FROM "device-management".alarm_cycle_owners
		WHERE tenant_id=? AND alarm_id=? FOR NO KEY UPDATE`, tenantOf(ctx), next.ID).Error)
	prune(0)
	require.NoError(t, owner.Rollback().Error)
	prune(1)
	prune(0)
	require.NoError(t, blocker.Rollback().Error)
	prune(1)
	require.NoError(t, schema.NewAlarmCyclesSchema().Migrate(api.RDB.Database.WithContext(core.WithSystemContext(t.Context()))))
	_, err = api.AcknowledgeAlarm(ctx, late.Token, nil)
	require.NoError(t, err)
	prune(0)
	n, err := api.backfillAlarmCycles(ctx, 10)
	require.NoError(t, err)
	require.Zero(t, n)
	_, err = api.backfillAlarmCycles(t.Context(), 1)
	require.ErrorIs(t, err, core.ErrNoTenant)
	_, err = api.expireAlarmCycles(core.WithSystemContext(ctx), cutoff, 1)
	require.ErrorIs(t, err, core.ErrNoTenant)
	var ids []uint
	require.NoError(t, db.Raw(`SELECT alarm_id FROM "device-management".alarm_cycles`).Scan(&ids).Error)
	require.ElementsMatch(t, []uint{edge.ID, open.ID, foreign.ID}, ids)
	var facts []string
	require.NoError(t, db.Raw(`SELECT kind FROM "device-management".alarm_cycle_milestones`).Scan(&facts).Error)
	require.ElementsMatch(t, []string{"CLEAR", "CLEAR", "ACK"}, facts)
	require.NoError(t, db.First(late, late.ID).Error)
	require.True(t, late.Acknowledged)
	require.NoError(t, db.Model(late).Updates(map[string]any{
		"state": "ACTIVE", "raised_time": tsec(60), "cleared_time": nil, "acknowledged": false, "acknowledged_time": nil,
	}).Error)
	require.NoError(t, api.MaintainAlarmCycles(t.Context(), 30))
	require.NoError(t, db.Raw(`SELECT alarm_id FROM "device-management".alarm_cycles`).Scan(&ids).Error)
	require.ElementsMatch(t, []uint{open.ID, late.ID}, ids)
}

// Hold expiry open after the delete. An ACK that can still see the old
// snapshot must wait, recheck the parent, and succeed without an orphan.
func TestAlarmCyclesACKDuringExpiry(t *testing.T) {
	api, ctx, _ := ownershipPgRig(t, 1)
	api.suppressAlarmEventKickForTest = true
	a := alarmOutboxSeed(t, api, ctx, "overlap")
	db := api.RDB.DB(ctx)
	require.NoError(t, db.Model(a).Updates(map[string]any{"state": "CLEARED", "cleared_time": tsec(12)}).Error)
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	result := tx.Exec(`DELETE FROM "device-management".alarm_cycles WHERE tenant_id=? AND alarm_id=?`, tenantOf(ctx), a.ID)
	require.NoError(t, result.Error)
	require.EqualValues(t, 1, result.RowsAffected)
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
		t.Fatal("ACK still blocked after expiry")
	}
	require.NoError(t, db.First(a, a.ID).Error)
	require.True(t, a.Acknowledged)
	var n int
	require.NoError(t, db.Raw(`SELECT count(*) FROM "device-management".alarm_cycle_milestones WHERE tenant_id=?`, tenantOf(ctx)).Scan(&n).Error)
	require.Zero(t, n)
}

// A contributor already past the fence can still UPDATE its alarm. Without
// the prelock it takes the alarm and waits on the deleted owner, then the
// sweep waits on that alarm. With the prelock it waits on the alarm itself
// and loses the CAS after the sweep commits.
func TestAlarmCyclesPurgeAfterContributorFence(t *testing.T) {
	r := newScopeAlarmRig(t)
	r.api.suppressAlarmEventKickForTest = true
	r.raise(t, "acme-pump", "hot", tsec(1))
	r.resolve(t, "acme-pump", "hot", tsec(2))

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	sys := core.WithSystemContext(ctx)
	db := r.api.RDB.Database
	plan, err := tenantpurge.Classify(sys, db)
	require.NoError(t, err)
	attrprotocol.RegisterPurge(plan)

	pastFence, historyGone := make(chan struct{}), make(chan struct{})
	resumeWriter, resumeSweep := make(chan struct{}), make(chan struct{})
	require.NotNil(t, db.Callback().Update().Get("dc:tenant_fence_update"))
	require.NoError(t, db.Callback().Update().After("dc:tenant_fence_update").Before("gorm:update").
		Register("test:past-fence", func(tx *gorm.DB) {
			if _, ok := tx.Statement.Model.(*Alarm); ok && tx.Error == nil {
				close(pastFence)
				select {
				case <-resumeWriter:
				case <-ctx.Done():
				}
			}
		}))
	var deleted []string
	require.NoError(t, db.Callback().Raw().After("gorm:raw").Register("test:after-owners", func(tx *gorm.DB) {
		for _, table := range []string{"alarm_cycle_milestones", "alarm_cycles", "alarm_cycle_owners"} {
			if strings.HasPrefix(tx.Statement.SQL.String(), `DELETE FROM "device-management"."`+table+`"`) && tx.RowsAffected == 1 {
				deleted = append(deleted, table)
				if table == "alarm_cycle_owners" {
					close(historyGone)
					select {
					case <-resumeSweep:
					case <-ctx.Done():
					}
				}
			}
		}
	}))

	writer := make(chan error, 1)
	go func() {
		_, err := r.api.applyContributorEdgeOnce(core.WithTenant(ctx, r.tenant), r.devices["acme-pump"],
			RaiseAlarmRequest{AlarmKey: "hot", MetricKey: "temp", RuleID: "rule-hot", OccurredTime: tsec(3), RequiresPosition: new(bool)}, "MAJOR")
		writer <- err
	}()
	select {
	case <-pastFence:
	case err := <-writer:
		t.Fatalf("contributor did not reach the fence: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	epoch := time.Now()
	_, err = tenantpurge.PlantFence(sys, db, plan, r.tenant, epoch, epoch, nil)
	require.NoError(t, err)
	sweep := make(chan error, 1)
	go func() {
		_, err := tenantpurge.Sweep(sys, db, plan, r.tenant, epoch, nil)
		sweep <- err
	}()
	select {
	case <-historyGone:
	case err := <-sweep:
		t.Fatalf("sweep did not delete the owner: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	require.Equal(t, []string{"alarm_cycle_milestones", "alarm_cycles", "alarm_cycle_owners"}, deleted)
	close(resumeWriter)
	waitForBlockedBackend(t, db.WithContext(sys))
	close(resumeSweep)
	sweepErr, writerErr := <-sweep, <-writer
	require.NoError(t, sweepErr, "contributor returned %v", writerErr)
	require.ErrorIs(t, writerErr, errAlarmContributorConflict)
}

// Hold a real sweep between the two deletes. Exercise lock order
// independently of the fence. Expiry must skip the locked
// facts without taking a cycle lock that could block the sweep.
func TestAlarmCyclesPurgeOverlapAndFence(t *testing.T) {
	instance := fmt.Sprintf("dcpurgecycle%d", time.Now().UnixNano())
	prefix := slices.IndexFunc(schema.Migrations, func(m *gormigrate.Migration) bool {
		return m.ID == schema.NewAlarmCyclesSchema().ID
	})
	require.Positive(t, prefix)
	old := NewApi(postgresRdbManagerWithMigrations(t, instance, schema.Migrations[:prefix]))
	alarmOutboxSeed(t, old, core.WithTenant(t.Context(), "pending"), "pending")
	api := NewApi(postgresRdbManagerWithMigrations(t, instance, schema.Migrations))
	ctx := core.WithTenant(t.Context(), "victim")
	sys := core.WithSystemContext(t.Context())
	db := api.RDB.DB(ctx)
	a := alarmOutboxSeed(t, api, ctx, "closed")
	require.NoError(t, db.Model(a).Updates(map[string]any{"state": "CLEARED", "cleared_time": tsec(40), "acknowledged": true, "acknowledged_time": tsec(20)}).Error)
	plan, err := tenantpurge.Classify(sys, api.RDB.Database)
	require.NoError(t, err)
	attrprotocol.RegisterPurge(plan)
	epoch := time.Now()
	paused, resume := make(chan struct{}), make(chan struct{})
	require.NoError(t, db.Callback().Raw().After("gorm:raw").Register("test:after-facts", func(tx *gorm.DB) {
		if strings.HasPrefix(tx.Statement.SQL.String(), `DELETE FROM "device-management"."alarm_cycle_milestones"`) {
			close(paused)
			<-resume
		}
	}))
	done := make(chan error, 1)
	go func() {
		_, err := tenantpurge.Sweep(sys, api.RDB.Database, plan, "victim", epoch, nil)
		done <- err
	}()
	func() {
		defer close(resume)
		select {
		case <-paused:
		case err := <-done:
			t.Fatalf("purge did not pause between deletes: %v", err)
		case <-time.After(10 * time.Second):
			t.Fatal("purge did not reach milestones")
		}
		// Before the cycle delete can clear the pointer, the prelock must
		// already exclude other lockers of the owner.
		var available []uint
		require.NoError(t, db.Raw(`SELECT alarm_id FROM "device-management".alarm_cycle_owners
			WHERE tenant_id = ? AND alarm_id = ? FOR KEY SHARE SKIP LOCKED`, "victim", a.ID).Scan(&available).Error)
		require.Empty(t, available)
		n, err := api.expireAlarmCycles(ctx, tsec(50), 1)
		require.NoError(t, err)
		require.Zero(t, n)
	}()
	require.NoError(t, <-done)
	require.NoError(t, db.Callback().Raw().Remove("test:after-facts"))
	var count int
	require.NoError(t, db.Raw(`SELECT count(*) FROM "device-management".alarm_cycles`).Scan(&count).Error)
	require.Zero(t, count)

	// Leave eligible rows in both queues when the next sweep plants its fence.
	a = alarmOutboxSeed(t, api, ctx, "closed-again")
	require.NoError(t, db.Model(a).Updates(map[string]any{"state": "CLEARED", "cleared_time": tsec(40)}).Error)
	// An in-flight fence plant must exclude the batch before the new
	// fence row is visible to a READ COMMITTED check.
	plant := db.Begin()
	defer plant.Rollback()
	require.NoError(t, plant.Exec(`LOCK TABLE "device-management".purged_tenants IN ROW EXCLUSIVE MODE`).Error)
	_, err = api.backfillAlarmCycles(ctx, 1)
	require.True(t, rdb.IsLockNotAvailable(err), "backfill during plant: %v", err)
	_, err = api.expireAlarmCycles(ctx, tsec(50), 1)
	require.True(t, rdb.IsLockNotAvailable(err), "expiry during plant: %v", err)
	require.NoError(t, plant.Rollback().Error)
	_, err = tenantpurge.PlantFence(sys, api.RDB.Database, plan, "victim", epoch, time.Now(), nil)
	require.NoError(t, err)
	_, err = api.backfillAlarmCycles(ctx, 1)
	require.ErrorIs(t, err, rdb.ErrTenantPurged)
	_, err = api.expireAlarmCycles(ctx, tsec(50), 1)
	require.ErrorIs(t, err, rdb.ErrTenantPurged)
	_, err = api.removeDetachedCycles(ctx, 1)
	require.ErrorIs(t, err, rdb.ErrTenantPurged)
	_, err = tenantpurge.PlantFence(sys, api.RDB.Database, plan, "pending", epoch, time.Now(), nil)
	require.NoError(t, err)
	n, err := api.ClassifyUnclassifiedAlarms(sys)
	require.NoError(t, err)
	require.Positive(t, n)
	require.NoError(t, db.Raw(`SELECT count(*) FROM "device-management".alarms a
       WHERE tenant_id='pending' AND position_derived IS NOT NULL AND NOT EXISTS
       (SELECT FROM "device-management".alarm_cycle_owners o WHERE o.tenant_id=a.tenant_id AND o.alarm_id=a.id)`).Scan(&count).Error)
	require.Equal(t, 1, count)
	require.NoError(t, db.Raw(`SELECT count(*) FROM "device-management".alarm_cycles`).Scan(&count).Error)
	require.Equal(t, 1, count)
}

func TestAlarmCyclesBoundDeletedAlarmAndReportBacklog(t *testing.T) {
	api := NewApi(postgresRdbManagerWithMigrations(t, fmt.Sprintf("dchot%d", time.Now().UnixNano()), schema.Migrations))
	ctx := core.WithTenant(t.Context(), "hot")
	db := api.RDB.DB(ctx)
	a := alarmOutboxSeed(t, api, ctx, "single")
	const budget = 64 * alarmCycleBatch
	require.NoError(t, db.Exec(`WITH inserted AS (
 INSERT INTO "device-management".alarm_cycles
 (tenant_id,cycle_id,alarm_id,alarm_token,originator_type,originator_id,alarm_key,metric_key,severity,raised_at)
 SELECT tenant_id,gen_random_uuid(),alarm_id,alarm_token,originator_type,originator_id,alarm_key,metric_key,severity,raised_at
 FROM "device-management".alarm_cycles CROSS JOIN generate_series(1,?) RETURNING tenant_id, cycle_id)
 INSERT INTO "device-management".alarm_cycle_milestones (tenant_id,cycle_id,kind,occurred_at)
 SELECT tenant_id,cycle_id,'CLEAR',now()-interval '2 days' FROM inserted`, budget).Error)
	check := func(want int) {
		t.Helper()
		var n int
		require.NoError(t, db.Raw(`SELECT count(*) FROM "device-management".alarm_cycles`).Scan(&n).Error)
		require.Equal(t, want, n)
	}
	require.NoError(t, api.MaintainAlarmCycles(t.Context(), 3))
	check(budget + 1)
	require.NoError(t, db.Unscoped().Delete(a).Error)
	check(budget + 1)
	require.ErrorContains(t, api.MaintainAlarmCycles(t.Context(), 3), "deleted alarms backlog")
	check(1)
	require.NoError(t, api.MaintainAlarmCycles(t.Context(), 3))
	check(0)
	var owners int
	require.NoError(t, db.Raw(`SELECT count(*) FROM "device-management".alarm_cycle_owners`).Scan(&owners).Error)
	require.Zero(t, owners)
}

// An approval holds its proposal, then takes devices or alarms. The purge must wait for the
// proposal before it holds any of those, or the two close a cycle. The sweep retries after a
// deadlock, so count them rather than look at the result alone.
func TestAlarmCyclesPurgeWaitsForApproval(t *testing.T) {
	overlap := func(t *testing.T, api *Api, tenant string, proposal any, approve func() error) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
		defer cancel()
		sys := core.WithSystemContext(ctx)
		db := api.RDB.Database
		plan, err := tenantpurge.Classify(sys, db)
		require.NoError(t, err)
		attrprotocol.RegisterPurge(plan)
		held, resume := make(chan struct{}), make(chan struct{})
		var once sync.Once
		require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:proposal-held", func(tx *gorm.DB) {
			if tx.Error == nil && reflect.TypeOf(tx.Statement.Model) == reflect.TypeOf(proposal) &&
				strings.Contains(tx.Statement.SQL.String(), "FOR UPDATE") {
				once.Do(func() {
					close(held)
					select {
					case <-resume:
					case <-ctx.Done():
					}
				})
			}
		}))
		var deadlocks atomic.Int32
		watch := func(tx *gorm.DB) {
			if rdb.IsDeadlock(tx.Error) {
				deadlocks.Add(1)
			}
		}
		require.NoError(t, db.Callback().Query().After("gorm:query").Register("test:watch", watch))
		require.NoError(t, db.Callback().Raw().After("gorm:raw").Register("test:watch", watch))
		approval := make(chan error, 1)
		go func() { approval <- approve() }()
		select {
		case <-held:
		case err := <-approval:
			t.Fatalf("the approval never locked its proposal: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		sweep := make(chan error, 1)
		go func() {
			_, err := tenantpurge.Sweep(sys, db, plan, tenant, time.Now(), nil)
			sweep <- err
		}()
		waitForBlockedBackend(t, db.WithContext(sys))
		close(resume)
		approvalErr, sweepErr := <-approval, <-sweep
		require.NoError(t, approvalErr, "purge returned %v", sweepErr)
		require.NoError(t, sweepErr)
		require.Zero(t, deadlocks.Load())
	}

	t.Run("agent", func(t *testing.T) {
		api, ctx := newPostgresIntegrationApi(t)
		api.KillFeed = NewKillFeed(0, nil)
		api.KillFeed.Beat(api.KillFeed.Now())
		api.AgentDecider = &fixedExecutionDecider{fakeDecider: fakeDecider{act: approveOne(), exec: execApprove(1, "boss")}}
		alarmOutboxSeed(t, api, ctx, "a1")
		out, err := api.ProposeAlarmAction(ctx, rigAgent, AlarmProposalRequest{
			Action: AlarmProposalAck, AlarmTokens: []string{"a1"}, RequestId: "purged"})
		require.NoError(t, err)
		overlap(t, api, tenantOf(ctx), &AgentProposal{}, func() error {
			_, err := api.ApproveAgentProposal(ctx, approver("boss", time.Now()), out.Proposal.Token, out.Digest)
			return err
		})
	})
	t.Run("delegated", func(t *testing.T) {
		r, proposer := newDelegatedAlarmPGRig(t)
		grant := &r.api.DelegatedAlarmAuthority.(*delegatedAlarmAuthorityStub).grant
		grant.ProposerProof = submissionProof
		grant.Review.Authorities = []string{string(auth.AlarmDelegatedAckReview)}
		r.api.DelegatedAlarmReviewAuthority = reviewAuthorityFunc(func(context.Context, *DelegatedAlarmProposal) error { return nil })
		ctx := auth.WithClaims(r.operator, &auth.Claims{
			Tenant: r.tenant, TokenType: auth.TokenTypeAccess, Username: "reviewer", SessionID: "review-login",
			ScopeAnchors: []string{"customer:acme"},
			Authorities:  []string{string(auth.AlarmDelegatedAckReview), string(auth.AlarmRead)},
		})
		r.raiseWithToken(t, "acme-pump", "hot", "hot", time.Now().UTC().Truncate(time.Microsecond))
		req := DelegatedAlarmACKRequest{Customer: "acme", AlarmTokens: []string{"hot"}}
		preview, err := r.api.PreviewDelegatedAlarmACK(proposer, req)
		require.NoError(t, err)
		row, err := r.api.SubmitDelegatedAlarmACK(proposer, req, "purged", preview.Digest)
		require.NoError(t, err)
		overlap(t, r.api, r.tenant, &DelegatedAlarmProposal{}, func() error {
			_, err := r.api.ApproveDelegatedAlarmACK(ctx, "acme", row.Token, row.Digest)
			return err
		})
	})
}

// The foreign key step holds alarms when it comes to the owners table. A purge that has
// deleted owners and still has to delete alarms must not find the step waiting there.
func TestAlarmCyclesForeignKeyYieldsToPurge(t *testing.T) {
	api := NewApi(postgresRdbManagerWithMigrations(t, fmt.Sprintf("dcfkpurge%d", time.Now().UnixNano()), schema.Migrations))
	api.suppressAlarmEventKickForTest = true
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	sys := core.WithSystemContext(ctx)
	db := api.RDB.Database
	alarmOutboxSeed(t, api, core.WithTenant(ctx, "victim"), "open")
	// Back to the state of an upgrade that stopped just before the last step.
	require.NoError(t, db.WithContext(sys).Exec(`ALTER TABLE "device-management".alarm_cycle_owners
		DROP CONSTRAINT fk_alarm_cycle_owner_alarm`).Error)
	plan, err := tenantpurge.Classify(sys, db)
	require.NoError(t, err)
	attrprotocol.RegisterPurge(plan)

	ownersGone, resume := make(chan struct{}), make(chan struct{})
	var refused, deadlocks atomic.Int32
	require.NoError(t, db.Callback().Raw().Before("gorm:raw").Register("test:late-attempt", func(tx *gorm.DB) {
		q := tx.Statement.SQL.String()
		if strings.HasPrefix(q, `LOCK TABLE "device-management".alarm_cycle_owners`) ||
			strings.Contains(q, "ADD CONSTRAINT fk_alarm_cycle_owner_alarm") {
			// AlterBusyTable allows this wait late in its budget, longer than deadlock_timeout.
			_ = tx.AddError(tx.Session(&gorm.Session{NewDB: true}).Exec("SET LOCAL lock_timeout = '8s'").Error)
		}
	}))
	require.NoError(t, db.Callback().Raw().After("gorm:raw").Register("test:watch", func(tx *gorm.DB) {
		q := tx.Statement.SQL.String()
		if rdb.IsDeadlock(tx.Error) {
			deadlocks.Add(1)
		}
		if rdb.IsLockNotAvailable(tx.Error) && strings.HasPrefix(q, `LOCK TABLE "device-management".alarm_cycle_owners`) {
			refused.Add(1)
		}
		if strings.HasPrefix(q, `DELETE FROM "device-management"."alarm_cycle_owners"`) {
			close(ownersGone)
			select {
			case <-resume:
			case <-ctx.Done():
			}
		}
	}))
	sweep, migrated := make(chan error, 1), make(chan error, 1)
	go func() {
		_, err := tenantpurge.Sweep(sys, db, plan, "victim", time.Now(), nil)
		sweep <- err
	}()
	select {
	case <-ownersGone:
	case err := <-sweep:
		t.Fatalf("the purge did not delete the owners: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	go func() { migrated <- schema.NewAlarmCyclesSchema().Migrate(db.WithContext(sys)) }()
	// Let the purge go on once the step was refused or, without the refusal, waits.
	require.Eventually(t, func() bool {
		var waiting int64
		err := db.WithContext(sys).Raw(`SELECT count(*) FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&waiting).Error
		return err == nil && (refused.Load() > 0 || waiting > 0)
	}, 30*time.Second, 20*time.Millisecond)
	close(resume)
	require.NoError(t, <-sweep)
	require.NoError(t, <-migrated)
	require.Zero(t, deadlocks.Load())
	require.Positive(t, refused.Load())
	var linked bool
	require.NoError(t, db.WithContext(sys).Raw(`SELECT convalidated FROM pg_constraint
		WHERE conname = 'fk_alarm_cycle_owner_alarm'`).Scan(&linked).Error)
	require.True(t, linked)
}

// A fresh install starts with empty tables and no statistics, and a session keeps the plans it
// made then. Each transition must still read a few index entries, not every row of the tenant.
func TestAlarmCyclesTransitionReadsAreBoundedWithoutStatistics(t *testing.T) {
	// The fault is a lookup that reads all 5000 rows for each alarm. A snapshot held elsewhere in the
	// database keeps dead index entries readable, which takes the most from 9 to 15 entries per alarm.
	const alarms, sample, entryBound, pageBound = 5000, 50, 40, 60
	api := NewApi(postgresRdbManagerWithMigrations(t, fmt.Sprintf("dccold%d", time.Now().UnixNano()), schema.Migrations))
	sys := core.WithSystemContext(t.Context())
	db := api.RDB.Database.WithContext(sys)
	tables := []string{"alarms", "alarm_cycle_owners", "alarm_cycles", "alarm_cycle_milestones"}
	for _, table := range tables {
		require.NoError(t, db.Exec(`ALTER TABLE "device-management".`+table+` SET (autovacuum_enabled = false)`).Error)
	}
	raise := func(tx *gorm.DB, from, to int) {
		t.Helper()
		require.NoError(t, tx.Exec(`INSERT INTO "device-management".alarms
			(id, tenant_id, token, originator_type, originator_id, alarm_key, metric_key, state, severity, raised_time, position_derived)
			SELECT i, 'cold', i::text, 'device', i, 'hot', 'temp', 'ACTIVE', 'MAJOR', now(), false
			FROM generate_series(?::bigint, ?::bigint) i`, from, to).Error)
	}
	steps := []struct{ name, sql string }{
		{"severity", `UPDATE "device-management".alarms SET severity = CASE severity WHEN 'MAJOR' THEN 'MINOR' ELSE 'MAJOR' END WHERE id BETWEEN ? AND ?`},
		{"acknowledge", `UPDATE "device-management".alarms SET acknowledged = true, acknowledged_time = now() WHERE id BETWEEN ? AND ?`},
		{"clear", `UPDATE "device-management".alarms SET state = 'CLEARED', cleared_time = now() WHERE id BETWEEN ? AND ?`},
		{"raise again", `UPDATE "device-management".alarms SET state = 'ACTIVE', raised_time = now(), cleared_time = NULL,
			acknowledged = false, acknowledged_time = NULL WHERE id BETWEEN ? AND ?`},
		{"withhold", `UPDATE "device-management".alarms SET position_derived = NULL WHERE id BETWEEN ? AND ?`},
		{"delete", `DELETE FROM "device-management".alarms WHERE id BETWEEN ? AND ?`},
		{"remove history", `WITH gone AS (DELETE FROM "device-management".alarm_cycles WHERE alarm_id BETWEEN ? AND ? RETURNING alarm_id)
			SELECT DISTINCT alarm_id FROM gone`},
		{"remove owner", `DELETE FROM "device-management".alarm_cycle_owners WHERE alarm_id BETWEEN ? AND ?`},
	}
	type read struct{ entries, pages int64 }
	// A column skipped in the middle of an index shows in the pages read, not in the entries.
	reads := func(tx *gorm.DB) (out map[string]read) {
		t.Helper()
		var rows []struct {
			Name    string
			Entries int64
			Pages   int64
		}
		require.NoError(t, tx.Raw(`SELECT indexrelname AS name, pg_stat_get_xact_tuples_returned(indexrelid) AS entries,
				pg_stat_get_xact_blocks_fetched(indexrelid) AS pages
			FROM pg_stat_user_indexes WHERE schemaname = 'device-management' AND relname IN ?`, tables).Scan(&rows).Error)
		require.Greater(t, len(rows), len(tables))
		out = map[string]read{}
		for _, row := range rows {
			out[row.Name] = read{row.Entries, row.Pages}
		}
		return out
	}
	measure := func(tx *gorm.DB, session, name string, run func(*gorm.DB)) {
		t.Helper()
		require.NoError(t, tx.Transaction(func(tx *gorm.DB) error {
			before := reads(tx)
			run(tx)
			var total read
			for index, now := range reads(tx) {
				entries, pages := now.entries-before[index].entries, now.pages-before[index].pages
				if entries+pages > 0 {
					total.entries += entries
					total.pages += pages
					t.Logf("%s, %s: %s, %.1f entries and %.1f pages per alarm", session, name, index, float64(entries)/sample, float64(pages)/sample)
				}
			}
			require.Positive(t, total.entries, "nothing was counted")
			assert.LessOrEqualf(t, total.entries, int64(entryBound*sample), "%s, %s: index entries read for %d alarms", session, name, sample)
			assert.LessOrEqualf(t, total.pages, int64(pageBound*sample), "%s, %s: index pages read for %d alarms", session, name, sample)
			return nil
		}))
	}
	check := func(tx *gorm.DB, session string, first int) {
		for _, step := range steps {
			measure(tx, session, step.name, func(tx *gorm.DB) {
				res := tx.Exec(step.sql, first, first+sample-1)
				require.NoError(t, res.Error)
				require.EqualValues(t, sample, res.RowsAffected)
			})
		}
		measure(tx, session, "first raise", func(tx *gorm.DB) { raise(tx, alarms+first, alarms+first+sample-1) })
	}
	require.NoError(t, db.Connection(func(tx *gorm.DB) error {
		// Enough rounds on almost empty tables for the session to settle on its plans.
		for i := 10*alarms + 1; i <= 10*alarms+10; i++ {
			raise(tx, i, i)
			for _, step := range steps {
				require.NoError(t, tx.Exec(step.sql, i, i).Error)
			}
		}
		raise(tx, 1, alarms)
		check(tx, "session older than the rows", 1)
		// Plan again, now against the filled tables, as a new session would.
		require.NoError(t, tx.Exec("DISCARD PLANS").Error)
		check(tx, "new session", 1+2*sample)
		return nil
	}))
	var analyzed int
	require.NoError(t, db.Raw(`SELECT count(*) FROM pg_stat_user_tables WHERE schemaname = 'device-management'
		AND relname IN ? AND coalesce(last_analyze, last_autoanalyze) IS NOT NULL`, tables).Scan(&analyzed).Error)
	require.Zero(t, analyzed)
}

// Without statistics, two usable indexes can cost the same and the choice is luck. So the unique
// keys must be the only indexes that PostgreSQL can use for these lookups: without them it has
// to read the table, even when that is made expensive.
func TestAlarmCyclesLookupsCanUseOnlyTheirUniqueKeys(t *testing.T) {
	api := NewApi(postgresRdbManagerWithMigrations(t, fmt.Sprintf("dckeys%d", time.Now().UnixNano()), schema.Migrations))
	db := api.RDB.Database.WithContext(core.WithSystemContext(t.Context()))
	for _, lookup := range []struct {
		table, where string
		keys         []string
	}{
		{"alarm_cycle_owners", "alarm_id = 1", []string{"alarm_cycle_owners_pkey"}},
		{"alarm_cycles", "cycle_id = '00000000-0000-0000-0000-000000000001'", []string{"alarm_cycles_pkey"}},
		{"alarms", "id = 1", []string{"alarms_pkey", "uix_alarms_cycle_owner"}},
	} {
		t.Run(lookup.table, func(t *testing.T) {
			tx := db.Begin()
			require.NoError(t, tx.Error)
			defer tx.Rollback()
			require.NoError(t, tx.Exec("SET LOCAL enable_seqscan = off").Error)
			plan := func() string {
				t.Helper()
				var lines []string
				require.NoError(t, tx.Raw(`EXPLAIN SELECT 1 FROM "device-management".`+lookup.table+
					` WHERE tenant_id = 'cold' AND `+lookup.where).Scan(&lines).Error)
				return strings.Join(lines, "\n")
			}
			require.Contains(t, plan(), "Index")
			for _, key := range lookup.keys {
				drop := `DROP INDEX "device-management".` + key + ` CASCADE`
				if strings.HasSuffix(key, "_pkey") {
					drop = `ALTER TABLE "device-management".` + lookup.table + ` DROP CONSTRAINT ` + key + ` CASCADE`
				}
				require.NoError(t, tx.Exec(drop).Error)
			}
			require.Contains(t, plan(), "Seq Scan")
			require.NotContains(t, plan(), "Index")
		})
	}
}
