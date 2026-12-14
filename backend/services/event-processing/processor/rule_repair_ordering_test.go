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

// The loop may apply an eviction before a repair that was queued ahead of it passed its fence
// check: the repair must not reinstall the evicted tenant's rules.
func TestRepairQueuedBeforeAnEvictionIsNotInstalledAfterIt(t *testing.T) {
	rig := evictedRig(t)
	require.NoError(t, rig.rp.signalRuleRepair(context.Background(), "acme", "p", "p@1",
		[]dmcontract.PublishedDetectionRule{{Token: "hot", Definition: hotRule}}, nil))
	require.Len(t, rig.rp.ruleUpdates, 1)
	require.NoError(t, rig.rp.applyTenantPurge("acme").err)
	rig.pump()
	_, live := rig.rp.registry.Lookup(runtime.PublishedRuleID("acme", "p@1", "hot"))
	assert.False(t, live, "an evicted tenant's rules must not be reinstalled")

	// A later send for the same token (a successor tenant once the fence is lifted) installs.
	require.NoError(t, rig.rp.signalRuleRepair(context.Background(), "acme", "p", "p@1",
		[]dmcontract.PublishedDetectionRule{{Token: "hot", Definition: hotRule}}, nil))
	rig.pump()
	_, live = rig.rp.registry.Lookup(runtime.PublishedRuleID("acme", "p@1", "hot"))
	assert.True(t, live)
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
