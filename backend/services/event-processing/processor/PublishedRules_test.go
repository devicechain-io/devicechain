// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"testing"
	"time"

	dmcontract "github.com/devicechain-io/dc-device-management/contract"
	detectcore "github.com/devicechain-io/dc-event-processing/internal/detect/core"
	"github.com/devicechain-io/dc-event-processing/internal/runtime"
	"github.com/devicechain-io/dc-event-processing/model"
	dccore "github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func plantRuleFence(t *testing.T, db *gorm.DB) {
	t.Helper()
	now := time.Now().UTC()
	require.NoError(t, db.WithContext(dccore.WithSystemContext(context.Background())).Create(
		&rdb.PurgedTenant{Token: "acme", Epoch: now, PlantedAt: now}).Error)
}

func TestPurgedTenantRuleFactIsAckedWithoutReinstallingRule(t *testing.T) {
	rig := newReconcileRig(t, newDmWorld(t))
	db := rig.db // tenant scoping is already registered
	require.NoError(t, rdb.RegisterTokenGrammar(db))
	require.NoError(t, rdb.RegisterAuditJournal(db))
	require.NoError(t, rdb.RegisterTenantFence(db))
	require.NoError(t, db.AutoMigrate(&rdb.AuditEvent{}))
	plantRuleFence(t, db)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	rig.rp.procCtx = ctx

	deliver := func(tenant string, want int) {
		t.Helper()
		ack := &fakeAck{}
		msg := factMsg(t, 1, tenant, "p@1", ack, dmcontract.PublishedDetectionRule{Token: "hot", Definition: hotRule})
		require.True(t, rig.rp.handleRuleFact(msg, true))
		require.Equal(t, 1, ack.acks)
		assert.Len(t, rig.rp.ruleUpdates, want, tenant)
		rig.pump()
		rows, err := rig.rp.RuleStore.LoadTenant(ctx, tenant)
		require.NoError(t, err)
		assert.Len(t, rows, want, tenant)
		_, live := rig.rp.registry.Lookup(runtime.PublishedRuleID(tenant, "p@1", "hot"))
		assert.Equal(t, want == 1, live, tenant)
	}
	deliver("acme", 0)
	require.Zero(t, rig.measure("d1", "p@1", "90"))
	deliver("beta", 1)
	rig.rp.handle(measuredMsg(t, 2, "beta", "d1", "p@1", "temp", "90", &fakeAck{}))
	rig.rp.checkpoint(ctx)
	assert.Equal(t, 1, rig.derived.writes)
}

func failNextActiveReload(t *testing.T, rig *reconcileRig) {
	t.Helper()
	// Load uses a single row destination. Leave the initial LoadTenant slice read alone.
	failOnce := true
	require.NoError(t, rig.db.Callback().Query().Before("gorm:query").Register("test:fail_reload", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*model.ProfileActive); ok && failOnce {
			failOnce = false
			tx.AddError(errors.New("active reload unavailable"))
		}
	}))
}

func failedRuleReload(t *testing.T) *reconcileRig {
	t.Helper()
	dm := newDmWorld(t)
	dm.profile("p", map[string]string{"hot": hotRule, "dead": deadRule})
	dm.deviceType("sensor", "p")
	dm.device("d1", "sensor")
	dm.publish("p")
	dm.publish("p") // lost
	rig := newReconcileRig(t, dm)
	rig.deliverRules(0)
	rig.deliverRoster(0)

	failNextActiveReload(t, rig)
	rig.sweep()
	require.Equal(t, 1.0, rig.failures(projectionRules))
	dump := rig.dump()
	require.Len(t, dump.Actives, 1)
	require.Equal(t, "p@2", dump.Actives[0].ActiveVersionToken)
	require.Len(t, dump.Rules, 4)
	require.True(t, rig.rp.armer.AbsenceLive(detectcore.SeriesKey{Rule: "acme/p@1/dead", Series: "d1"}))
	require.Zero(t, rig.measure("d1", "p@2", "90"))
	return rig
}

func TestRuleRepairRetriesLiveInstallationAfterActiveReloadFailure(t *testing.T) {
	rig := failedRuleReload(t)
	before := rig.writes.Load()
	rig.sweep()
	assert.Equal(t, before, rig.writes.Load())
	assert.Equal(t, 1.0, rig.failures(projectionRules))
	assert.True(t, rig.rp.armer.AbsenceLive(detectcore.SeriesKey{Rule: "acme/p@2/dead", Series: "d1"}))
	assert.False(t, rig.rp.armer.AbsenceLive(detectcore.SeriesKey{Rule: "acme/p@1/dead", Series: "d1"}))
	assert.Equal(t, 1, rig.measure("d1", "p@2", "90"))
	require.True(t, rig.rp.reconcileFacts(context.Background()))
	require.Empty(t, rig.rp.ruleUpdates, "a completed repair must not signal again")
}

func TestRuleRepairRetryRespectsInterveningPurge(t *testing.T) {
	rig := failedRuleReload(t)
	require.Contains(t, rig.rp.factAbsent.ruleRetries, "acme")
	plantRuleFence(t, rig.db)
	require.True(t, rig.rp.reconcileFacts(context.Background()))
	require.NotContains(t, rig.rp.factAbsent.ruleRetries, "acme")
	require.Empty(t, rig.rp.ruleUpdates, "the retry cannot reinstall a fenced tenant's rules")
}

// A write that committed before a later one failed is invisible to the next sweep's ordinary
// diff, so the sweep must remember to hand it to the live engine.
func TestRuleRepairRetriesAfterAMidLoopWriteFailure(t *testing.T) {
	dm := newDmWorld(t)
	dm.profile("p", map[string]string{"hot": hotRule, "dead": deadRule})
	dm.deviceType("sensor", "p")
	dm.device("d1", "sensor")
	dm.publish("p") // lost: never delivered
	rig := newReconcileRig(t, dm)
	rig.deliverRoster(0)

	creates := 0
	require.NoError(t, rig.db.Callback().Create().Before("gorm:create").Register("test:fail_second_rule", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*model.DetectRule); ok {
			creates++
			if creates == 2 {
				_ = tx.AddError(errors.New("second rule write unavailable"))
			}
		}
	}))
	rig.sweep()
	require.Equal(t, 2, creates)
	require.Contains(t, rig.rp.factAbsent.ruleRetries, "acme", "the committed rule must be remembered")
	live := func(rule string) bool {
		_, ok := rig.rp.registry.Lookup(runtime.PublishedRuleID("acme", "p@1", rule))
		return ok
	}
	require.False(t, live("hot") && live("dead"))

	rig.sweep()
	assert.Empty(t, rig.rp.factAbsent.ruleRetries)
	assert.True(t, live("hot"), "the rule committed before the failure is installed")
	assert.True(t, live("dead"))
}

// A retry must not put an older version back once a newer one is active.
func TestRuleRepairRetryDoesNotReinstallASupersededVersion(t *testing.T) {
	rig := failedRuleReload(t)
	ctx := dccore.WithTenant(context.Background(), "acme")
	require.NoError(t, rig.db.WithContext(ctx).Model(&model.ProfileActive{}).
		Where("profile_token = ?", "p").Updates(map[string]any{
		"active_version_token": "p@3", "published_at": time.Now().Add(2 * time.Hour)}).Error)
	require.True(t, rig.rp.reconcileFacts(context.Background()))
	assert.Empty(t, rig.rp.factAbsent.ruleRetries)
	assert.Len(t, rig.rp.ruleUpdates, 1, "only the ordinary active-version repair may signal, not the stale retry")
}

func TestRuleRepairInstallationRechecksThePurgeFence(t *testing.T) {
	rig := newReconcileRig(t, newDmWorld(t))
	require.NoError(t, rdb.RegisterTokenGrammar(rig.db))
	require.NoError(t, rdb.RegisterAuditJournal(rig.db))
	require.NoError(t, rdb.RegisterTenantFence(rig.db))
	require.NoError(t, rig.db.AutoMigrate(&rdb.AuditEvent{}))
	plantRuleFence(t, rig.db)
	err := rig.rp.signalRuleRepair(context.Background(), "acme", "p", "p@1",
		[]dmcontract.PublishedDetectionRule{{Token: "hot", Definition: hotRule}}, nil)
	require.ErrorIs(t, err, rdb.ErrTenantPurged)
	require.Empty(t, rig.rp.ruleUpdates)
}

func TestRuleRepairRetriesCommittedDeletion(t *testing.T) {
	dm := newDmWorld(t)
	dm.profile("p", map[string]string{"dead": deadRule})
	dm.publish("p")
	rig := newReconcileRig(t, dm)
	rig.deliverRules(0)
	// Seed a divergent rule through the consumer so it has both a row and a raised latch.
	const id = "acme/p@1/obsolete"
	msg := factMsg(t, 1, "acme", "p@1", &fakeAck{}, dmcontract.PublishedDetectionRule{Token: "obsolete", Definition: hotRule})
	require.True(t, rig.rp.handleRuleFact(msg, true))
	rig.pump()
	require.Equal(t, 1, rig.measure("d1", "p@1", "90"))
	require.NotZero(t, rig.rp.engine.LiveKeyCounts()[id])

	failNextActiveReload(t, rig)
	rig.sweep()
	require.Equal(t, 1.0, rig.failures(projectionRules))
	rows := rig.dump().Rules
	require.Len(t, rows, 1)
	require.Equal(t, "dead", rows[0].RuleToken)
	_, live := rig.rp.registry.Lookup(id)
	require.True(t, live, "the failed reload left the deleted rule installed")

	writes := rig.writes.Load()
	rig.sweep()
	assert.Equal(t, writes, rig.writes.Load())
	_, live = rig.rp.registry.Lookup(id)
	assert.False(t, live, "retry left the deleted rule installed")
	assert.Zero(t, rig.rp.engine.LiveKeyCounts()[id])
	assert.Zero(t, rig.measure("d2", "p@1", "90"), "obsolete rule fired on a fresh series")
	require.True(t, rig.rp.reconcileFacts(context.Background()))
	assert.Empty(t, rig.rp.ruleUpdates)
	assert.Equal(t, writes, rig.writes.Load())
}

func TestRuleRepairRetriesFollowTenantListing(t *testing.T) {
	rig := newReconcileRig(t, newDmWorld(t))
	retries := rig.rp.factAbsent.ruleRetries
	pending := pendingRuleRepair{profile: "p", version: "p@1", tokens: []string{"hot"}}
	retries["gone"], retries["acme"] = pending, pending

	rig.src.failOn = func(string, int) error { return errors.New("listing unavailable") }
	ctx := context.Background()
	require.False(t, rig.rp.reconcileFacts(ctx))
	assert.Equal(t, map[string]pendingRuleRepair{"gone": pending, "acme": pending}, retries)

	// Listing recovers. Keep acme's retry pending by failing the profile read.
	rig.src.failOn = func(door string, _ int) error {
		if door == "activeProfileRules" {
			return errors.New("profiles unavailable")
		}
		return nil
	}
	require.False(t, rig.rp.reconcileFacts(ctx))
	assert.Equal(t, map[string]pendingRuleRepair{"acme": pending}, retries)

	rig.src.failOn = nil
	rig.src.tenants = []string{"gone"}
	require.True(t, rig.rp.reconcileFacts(ctx))
	assert.Empty(t, rig.rp.ruleUpdates, "reused tenant token inherited a retry")
	assert.Empty(t, retries)
}
