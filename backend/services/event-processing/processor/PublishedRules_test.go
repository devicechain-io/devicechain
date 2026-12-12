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

	// Load uses a single row destination. Leave the initial LoadTenant slice read alone.
	failOnce := true
	require.NoError(t, rig.db.Callback().Query().Before("gorm:query").Register("test:fail_reload", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*model.ProfileActive); ok && failOnce {
			failOnce = false
			tx.AddError(errors.New("active reload unavailable"))
		}
	}))
	rig.sweep()
	require.False(t, failOnce)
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
	plantRuleFence(t, rig.db)
	require.True(t, rig.rp.reconcileFacts(context.Background()))
	require.Empty(t, rig.rp.ruleUpdates, "the retry cannot reinstall a fenced tenant's rules")
}
