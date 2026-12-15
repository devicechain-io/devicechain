// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	dmcontract "github.com/devicechain-io/dc-device-management/contract"
	detectcore "github.com/devicechain-io/dc-event-processing/internal/detect/core"
	"github.com/devicechain-io/dc-event-processing/internal/runtime"
	"github.com/devicechain-io/dc-event-processing/model"
	"github.com/devicechain-io/dc-microservice/messaging"
	"github.com/devicechain-io/dc-microservice/rdb"
	"github.com/devicechain-io/dc-microservice/streams"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// A repair that committed some of a version's rules and then failed must still install them
// when the version it failed to activate is not yet active: the predecessor still active is not
// a version that supersedes the retry.
func TestRuleRepairRetryUnderThePredecessorKeepsCommittedRules(t *testing.T) {
	dm := newDmWorld(t)
	dm.profile("p", map[string]string{"hot": hotRule, "dead": deadRule})
	dm.deviceType("sensor", "p")
	dm.device("d1", "sensor")
	dm.publish("p")
	dm.publish("p") // lost
	rig := newReconcileRig(t, dm)
	rig.deliverRules(0)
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
	require.Contains(t, rig.rp.factAbsent.ruleRetries, "acme")
	active, found, err := rig.rp.ProfileActiveStore.Load(context.Background(), "acme", "p")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "p@1", active.ActiveVersionToken, "the failed sweep never reached activation")

	rig.sweep()
	assert.Empty(t, rig.rp.factAbsent.ruleRetries)
	for _, rule := range []string{"hot", "dead"} {
		_, live := rig.rp.registry.Lookup(runtime.PublishedRuleID("acme", "p@2", rule))
		assert.True(t, live, "p@2/%s must be live once p@2 is active", rule)
	}
	assert.True(t, rig.rp.armer.AbsenceLive(detectcore.SeriesKey{Rule: "acme/p@2/dead", Series: "d1"}))
	assert.Equal(t, 1, rig.measure("d1", "p@2", "90"))
}

// A repair that read an active version before a newer one was applied must not, applied last,
// put the older one back in the dead-man armer.
func TestStaleRepairCannotRegressDeadmanArming(t *testing.T) {
	dm := newDmWorld(t)
	dm.profile("p", map[string]string{"dead": deadRule})
	dm.deviceType("sensor", "p")
	dm.device("d1", "sensor")
	for i := 0; i < 3; i++ {
		dm.publish("p")
		time.Sleep(5 * time.Millisecond) // distinct activation instants
	}
	rig := newReconcileRig(t, dm)
	rig.deliverRules(0, 1)
	rig.deliverRoster(0)
	require.True(t, rig.rp.armer.AbsenceLive(detectcore.SeriesKey{Rule: "acme/p@2/dead", Series: "d1"}))

	// Pause the repair right after it reads the active version (p@2).
	var armed atomic.Bool
	read := make(chan struct{})
	resume := make(chan struct{})
	require.NoError(t, rig.db.Callback().Query().After("gorm:query").Register("test:pause_repair", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*model.ProfileActive); ok && armed.CompareAndSwap(true, false) {
			close(read)
			<-resume
		}
	}))
	armed.Store(true)
	var wg sync.WaitGroup
	wg.Add(1)
	var sendErr error
	go func() {
		defer wg.Done()
		sendErr = rig.rp.signalRuleRepair(context.Background(), "acme", "p", "p@2", nil, nil)
	}()
	<-read
	// p@3 reaches the worker first.
	rig.deliverRules(2)
	require.True(t, rig.rp.armer.AbsenceLive(detectcore.SeriesKey{Rule: "acme/p@3/dead", Series: "d1"}))
	close(resume)
	wg.Wait()
	require.NoError(t, sendErr)
	require.Len(t, rig.rp.ruleUpdates, 1)
	rig.pump()

	assert.True(t, rig.rp.armer.AbsenceLive(detectcore.SeriesKey{Rule: "acme/p@3/dead", Series: "d1"}),
		"the newer version's dead-man stays armed")
	assert.False(t, rig.rp.armer.AbsenceLive(detectcore.SeriesKey{Rule: "acme/p@2/dead", Series: "d1"}),
		"the superseded version's dead-man is not re-armed")
}

func evictedRig(t *testing.T) *reconcileRig {
	t.Helper()
	rig := newReconcileRig(t, newDmWorld(t))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	rig.rp.procCtx = ctx
	return rig
}

// Both updates are waiting on the same worker when it evicts acme.
func TestRepairQueuedBeforeAnEvictionIsNotInstalledAfterIt(t *testing.T) {
	rig := evictedRig(t)
	send := func(tenant string) {
		t.Helper()
		require.NoError(t, rig.rp.signalRuleRepair(context.Background(), tenant, "p", "p@1",
			[]dmcontract.PublishedDetectionRule{{Token: "hot", Definition: hotRule}}, nil))
	}
	send("acme")
	send("beta")
	require.Len(t, rig.rp.ruleUpdates, 2)
	require.NoError(t, rig.rp.applyTenantPurge("acme").err)
	rig.pump()

	_, live := rig.rp.registry.Lookup("acme/p@1/hot")
	assert.False(t, live)
	_, live = rig.rp.registry.Lookup("beta/p@1/hot")
	assert.True(t, live, "evicting acme discarded beta's queued installation")
	assert.Zero(t, rig.measure("d1", "p@1", "90"))
	rig.seq++
	rig.rp.handle(measuredMsg(t, rig.seq, "beta", "d1", "p@1", "temp", "90", &fakeAck{}))
	rig.rp.checkpoint(context.Background())
	assert.Equal(t, 1, rig.derived.writes)

	send("acme")
	rig.pump()
	assert.Equal(t, 1, rig.measure("d1", "p@1", "90"))
}

// The same ordering on the live fact path: its writes passed the fence, then the eviction won the
// loop's select.
func TestRuleFactQueuedBeforeAnEvictionIsNotInstalledAfterIt(t *testing.T) {
	rig := evictedRig(t)
	msg := factMsg(t, 1, "acme", "p@1", &fakeAck{}, dmcontract.PublishedDetectionRule{Token: "hot", Definition: hotRule})
	require.True(t, rig.rp.handleRuleFact(msg, true))
	require.Len(t, rig.rp.ruleUpdates, 1)
	require.NoError(t, rig.rp.applyTenantPurge("acme").err)
	rig.pump()
	_, live := rig.rp.registry.Lookup(runtime.PublishedRuleID("acme", "p@1", "hot"))
	assert.False(t, live, "an evicted tenant's rules must not be reinstalled")
}

// Run the eviction synchronously inside the sender's last successful read.
// The repair reads the fence directly. The live consumer reloads the active
// version after its last fenced write.
func TestEvictionBetweenFenceCheckAndRuleSend(t *testing.T) {
	for _, path := range []string{"repair", "live"} {
		t.Run(path, func(t *testing.T) {
			dm := newDmWorld(t)
			dm.profile("p", map[string]string{"hot": hotRule, "dead": deadRule})
			dm.deviceType("sensor", "p")
			dm.device("d1", "sensor")
			dm.publish("p")
			rig := newReconcileRig(t, dm)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			rig.rp.procCtx = ctx
			rules := []dmcontract.PublishedDetectionRule{{Token: "hot", Definition: hotRule}, {Token: "dead", Definition: deadRule}}
			if path == "repair" {
				require.NoError(t, rig.rp.ProfileActiveStore.Upsert(ctx, &model.ProfileActive{
					Tenant: "acme", ProfileToken: "p", ActiveVersionToken: "p@1", PublishedAt: dm.activeSince("p")}))
			}
			send := func() {
				t.Helper()
				if path == "repair" {
					require.NoError(t, rig.rp.signalRuleRepair(ctx, "acme", "p", "p@1", rules, nil))
				} else {
					msg := messaging.NewConsumedMessage("dc.acme."+streams.DetectionRulesPublished, dm.rules.payloads[0], 0, nil, &fakeAck{})
					require.True(t, rig.rp.handleRuleFact(msg, true))
				}
			}
			evicted := false
			require.NoError(t, rig.db.Callback().Query().After("gorm:query").Register("test:evict_before_send", func(tx *gorm.DB) {
				_, fence := tx.Statement.Dest.(*rdb.PurgedTenant)
				_, active := tx.Statement.Dest.(*model.ProfileActive)
				if evicted || !(path == "repair" && fence || path == "live" && active) {
					return
				}
				require.NoError(t, tx.Error)
				require.Empty(t, rig.rp.ruleUpdates)
				evicted = true
				require.NoError(t, rig.rp.applyTenantPurge("acme").err)
			}))
			send()
			require.True(t, evicted)
			require.Len(t, rig.rp.ruleUpdates, 1)
			rig.pump()
			rig.deliverRoster(0) // a reused device must not inherit the previous tenant's rules
			check := func(want bool) {
				t.Helper()
				for _, token := range []string{"hot", "dead"} {
					_, live := rig.rp.registry.Lookup(runtime.PublishedRuleID("acme", "p@1", token))
					assert.Equal(t, want, live, token)
				}
				assert.Equal(t, want, rig.rp.armer.AbsenceLive(detectcore.SeriesKey{Rule: "acme/p@1/dead", Series: "d1"}))
			}
			check(false)
			assert.Empty(t, rig.rp.engine.ExpectedKeys())
			assert.Zero(t, rig.measure("d1", "p@1", "90"))
			send()
			rig.pump()
			check(true)
			assert.Equal(t, []detectcore.SeriesKey{{Rule: "acme/p@1/dead", Series: "d1"}}, rig.rp.engine.ExpectedKeys())
			assert.Equal(t, 1, rig.measure("d1", "p@1", "90"))
		})
	}
}
