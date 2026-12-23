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

	"github.com/devicechain-io/dc-device-management/schema"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Queue every pass before either connection is available. With separate
// lock and work connections the first two winners now wait for each other.
func TestBackgroundJobsTwoConnections(t *testing.T) {
	api := NewApi(postgresRdbManagerWithMigrations(t, "it_dm_small_pool", schema.Migrations))
	tenant := fmt.Sprintf("pool-%d", time.Now().UnixNano())
	tc := attributeTestTenant(tenant)
	db := api.RDB.DB(tc)
	_, err := api.CreateDeviceType(tc, &DeviceTypeCreateRequest{Token: "pump"})
	require.NoError(t, err)
	types, err := api.DeviceTypesByToken(tc, []string{"pump"})
	require.NoError(t, err)
	dev := Device{TokenReference: rdb.TokenReference{Token: "pump-1"}, DeviceTypeId: types[0].ID}
	require.NoError(t, db.Create(&dev).Error)
	queueCommitted(t, api, tc, []uint{dev.ID})
	require.NoError(t, queueAgentEffect(db, "proposal", &AlarmStateChangeEvent{
		AlarmToken: tenant, OriginatorType: "device", OriginatorId: dev.ID, EventType: AlarmEventRaised,
	}))
	require.NoError(t, db.Create(&PendingEntityDeletion{EntityType: "device", EntityId: 1, EntityToken: "gone", DeletedTime: time.Now()}).Error)
	require.NoError(t, db.Create(&PendingSessionKick{DeviceToken: "gone", Generation: 1, RequestedAt: time.Now()}).Error)
	require.NoError(t, db.Create(&AttributeGeneration{DeviceId: 999999, Scope: "SERVER", AttrKey: "orphan", Generation: 1}).Error)
	seedControlClaimRows(t, api, tenant, 1, time.Now().Add(-time.Hour))
	alarmOutboxQueue(t, api, tc, "alarm")
	seedExpiryOperation(t, api, tc, "due", FleetDispatchReady, time.Now())
	require.NoError(t, db.Create(&FleetTargetSnapshot{Token: "expired", GroupToken: "g", GroupId: 1, ExpiresAt: time.Now().Add(-time.Hour)}).Error)
	var named atomic.Bool
	api.SetAlarmPublisher(alarmOutboxPublisher(func(ctx context.Context, ev *AlarmStateChangeEvent, id string) error {
		if ev.AlarmToken == tenant && ev.DeviceToken == dev.Token && tenantOf(ctx) == tenant {
			named.Store(true)
		}
		return nil
	}))
	api.EntityDeletedPublisher = &deletionPublisher{}
	api.DeviceOwnershipPublisher = &countingOwnership{tenant: tenant}
	api.SessionKicker = &recordingKicker{}

	jobs := map[string]func(context.Context) error{
		"agent effects":  api.DrainAgentEffectsLocked,
		"alarm events":   api.DrainAlarmEventsLocked,
		"deletions":      api.DrainEntityDeletionsLocked,
		"ownership":      api.DrainOwnershipFactsLocked,
		"kicks":          api.DrainSessionKicksLocked,
		"orphans":        api.SweepAllDeviceAttributeOrphans,
		"control claims": api.SweepAllExpiredControlClaims,
		"expiry":         api.SweepExpiredFleetOperations,
		"maintenance":    api.MaintainFleetOperations,
		"settlement":     api.SweepFleetSettlement,
		"snapshots":      api.SweepExpiredFleetTargetSnapshots,
		"lag":            api.MeasureFleetReconcilerLag,
	}
	pool, err := api.RDB.Database.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(2)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	a, err := pool.Conn(ctx)
	require.NoError(t, err)
	defer a.Close()
	b, err := pool.Conn(ctx)
	require.NoError(t, err)
	defer b.Close()
	before := pool.Stats().WaitCount
	type result struct {
		name string
		err  error
	}
	done := make(chan result, len(jobs))
	for name, job := range jobs {
		go func() { done <- result{name, job(ctx)} }()
	}
	require.Eventually(t, func() bool { return pool.Stats().WaitCount-before == int64(len(jobs)) }, 3*time.Second, time.Millisecond)
	require.NoError(t, a.Close())
	require.NoError(t, b.Close())
	for range jobs {
		select {
		case r := <-done:
			require.NoError(t, r.err, r.name)
		case <-ctx.Done():
			t.Fatalf("background passes stalled with two connections: %+v", pool.Stats())
		}
	}
	require.Equal(t, int64(len(jobs)), pool.Stats().WaitCount-before, "a pass queued for a second connection")
	require.True(t, named.Load(), "agent effect must still name its device")
	require.Zero(t, unmarkedControlClaims(t, api, tenant))
	op, err := api.fleetOperationByToken(tc, "due")
	require.NoError(t, err)
	require.Equal(t, FleetDispatchAborted, op.Dispatch)
	for _, row := range []any{&PendingAlarmEvent{}, &FleetTargetSnapshot{}, &AgentEffectOutbox{}, &PendingEntityDeletion{}, &PendingSessionKick{}, &PendingOwnershipFact{}, &AttributeGeneration{}} {
		var n int64
		require.NoError(t, db.Model(row).Count(&n).Error)
		require.Zero(t, n, "%T", row)
	}
}

// A broker acknowledgement can outlive the lock. The old pass cannot
// delete on another session, and the retry must use the same dedup ID.
func TestAlarmRelayLosesSessionAfterSend(t *testing.T) {
	api := NewApi(postgresRdbManagerWithMigrations(t, "it_dm_small_pool", schema.Migrations))
	tc := attributeTestTenant(fmt.Sprintf("loss-%d", time.Now().UnixNano()))
	row := alarmOutboxQueue(t, api, tc, "loss")
	want := alarmEventDedupID(tenantOf(tc), row.ID)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	pool, err := api.RDB.Database.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(2)
	var sends int
	api.SetAlarmPublisher(alarmOutboxPublisher(func(_ context.Context, _ *AlarmStateChangeEvent, id string) error {
		if id == want {
			sends++
			if sends == 1 {
				var ended bool
				err := pool.QueryRowContext(ctx, `SELECT pg_terminate_backend(pid, 5000) FROM pg_locks
 WHERE locktype = 'advisory' AND granted AND objsubid = 1
 AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
 AND classid::bigint = (($1::bigint >> 32) & 4294967295) AND objid::bigint = ($1::bigint & 4294967295)`,
					rdb.AdvisoryLockKey(alarmEventDrainLockName)).Scan(&ended)
				require.NoError(t, err)
				require.True(t, ended)
			}
		}
		return nil
	}))
	require.Error(t, api.DrainAlarmEventsLocked(ctx))
	require.Len(t, alarmOutboxRows(t, api, tc), 1)
	require.NoError(t, api.DrainAlarmEventsLocked(ctx))
	require.Equal(t, 2, sends)
	require.Empty(t, alarmOutboxRows(t, api, tc))
}

// A device lookup that outlasts its limit must cost only the names. The effects
// of this tenant and of the one behind it are still sent, unnamed, and the
// pinned connection stays usable for every claim after the slow read.
func TestAgentEffectSlowNamingStillDeliversTwoTenants(t *testing.T) {
	api := NewApi(postgresRdbManagerWithMigrations(t, "it_dm_small_pool", schema.Migrations))
	suffix := time.Now().UnixNano()
	var tenants []string
	for i := range 2 {
		tenant := fmt.Sprintf("slow%d-%d", i, suffix)
		tc := attributeTestTenant(tenant)
		_, err := api.CreateDeviceType(tc, &DeviceTypeCreateRequest{Token: "pump"})
		require.NoError(t, err)
		types, err := api.DeviceTypesByToken(tc, []string{"pump"})
		require.NoError(t, err)
		dev := Device{TokenReference: rdb.TokenReference{Token: "pump-1"}, DeviceTypeId: types[0].ID}
		require.NoError(t, api.RDB.DB(tc).Create(&dev).Error)
		require.NoError(t, queueAgentEffect(api.RDB.DB(tc), "proposal", &AlarmStateChangeEvent{
			AlarmToken: tenant, OriginatorType: "device", OriginatorId: dev.ID, EventType: AlarmEventRaised,
		}))
		tenants = append(tenants, tenant)
	}
	var sent atomic.Int32
	api.SetAlarmPublisher(alarmOutboxPublisher(func(_ context.Context, ev *AlarmStateChangeEvent, _ string) error {
		require.Empty(t, ev.DeviceToken, "the slow lookup must leave the event unnamed")
		sent.Add(1)
		return nil
	}))
	// Make every device read outlast the limit, on the connection the read runs on.
	require.NoError(t, api.RDB.Database.Callback().Query().Before("gorm:query").Register("test:slow_device_lookup", func(tx *gorm.DB) {
		if tx.Error == nil && tx.Statement.Schema != nil && tx.Statement.Schema.Name == "Device" {
			_, err := tx.Statement.ConnPool.ExecContext(tx.Statement.Context, "SELECT pg_sleep(3)")
			tx.AddError(err)
		}
	}))
	defer api.RDB.Database.Callback().Query().Remove("test:slow_device_lookup")
	pool, err := api.RDB.Database.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(2)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	require.NoError(t, api.DrainAgentEffectsLocked(ctx))
	require.GreaterOrEqual(t, sent.Load(), int32(2))
	for _, tenant := range tenants {
		var n int64
		require.NoError(t, api.RDB.DB(attributeTestTenant(tenant)).Model(&AgentEffectOutbox{}).Count(&n).Error)
		require.Zero(t, n, tenant)
	}
}
