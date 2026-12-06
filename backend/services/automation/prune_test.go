// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"testing"
	"time"

	"github.com/devicechain-io/dc-automation/model"
	"github.com/devicechain-io/dc-automation/schema"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/service"
	"github.com/stretchr/testify/require"
)

// testPruner is a built prune task that never fires in a test's lifetime, for the tests that need
// the pod to have one and are about something else.
func testPruner(t *testing.T, rig *reconcilerRig) *intentPruner {
	t.Helper()
	p, err := buildIntentPruner(rig.ms, rig.store, time.Hour, model.PruneLimits{})
	require.NoError(t, err)
	return p
}

func testConfigurationCountRefresh(t *testing.T, rig *reconcilerRig) {
	t.Helper()
	saved := configurationCountsRefresh
	t.Cleanup(func() { configurationCountsRefresh = saved })
	require.NoError(t, schema.NewConfigurationCountsSchema().Migrate(rig.store.RDB.Database))
	require.NoError(t, wireConfigurationCountRefresh(rig.ms, rig.store, &wiring{}))
}

func stopPruner(t *testing.T, p *intentPruner) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	require.NoError(t, p.Stop(ctx))
	require.NoError(t, p.terminate(ctx))
}

const insertOldPlan = `INSERT INTO intent_plans (tenant_id, intent_id, version, epoch, claim_gen, mode, evaluated_at,
 inputs_digest, observation_digest, compiler_build, counts) VALUES (?, ?, 1, 1, ?, 'SHADOW', ?, 'd', 'o', 'b', '{}')`

// plantedPlans gives the rig's intent three plans a hundred days old and one of now, with the
// runtime row resting on the OLDEST, and returns the plan ids in order.
func plantedPlans(t *testing.T, rig *reconcilerRig) []int64 {
	t.Helper()
	db := rig.store.RDB.Database
	in, err := rig.store.IntentByToken(seamTenantCtx(), "watched")
	require.NoError(t, err)
	old := time.Now().UTC().Add(-100 * 24 * time.Hour)
	for gen, at := range []time.Time{old, old, old, time.Now().UTC()} {
		require.NoError(t, db.Exec(insertOldPlan, seamTenant, in.ID, 1_000_000+gen, at).Error)
	}
	var ids []int64
	require.NoError(t, db.WithContext(seamTenantCtx()).Model(&model.IntentPlan{}).Where("intent_id = ?", in.ID).Order("id").Pluck("id", &ids).Error)
	require.Len(t, ids, 4)
	require.NoError(t, db.Exec(`INSERT INTO intent_runtime (intent_id, tenant_id, last_plan_id) VALUES (?, ?, ?)`, in.ID, seamTenant, ids[0]).Error)
	require.NoError(t, db.Exec(`INSERT INTO intent_prune_queue (intent_id, tenant_id, due_at) VALUES (?, ?, ?)`, in.ID, seamTenant, old).Error)
	return ids
}

func planIDs(t *testing.T, rig *reconcilerRig) []int64 {
	t.Helper()
	var ids []int64
	require.NoError(t, rig.store.RDB.Database.WithContext(seamTenantCtx()).Model(&model.IntentPlan{}).Order("id").Pluck("id", &ids).Error)
	return ids
}

// The pod's prune task deletes what is past retention, keeps the plan the status rests on, and
// counts what it deleted on a series that exists before the first pass.
func TestThePlanPruneRunsOnThePod(t *testing.T) {
	rig := newReconcilerRig(t)
	ids := plantedPlans(t, rig)

	p, err := buildIntentPruner(rig.ms, rig.store, testInterval, model.PruneLimits{})
	require.NoError(t, err)
	pruned, ok := series(t, rig.reg, "devicechain_automation_intent_plans_pruned_total", nil)
	require.True(t, ok, "the counter exists before any pass has run")
	require.Zero(t, pruned)
	for _, outcome := range []string{core.PassComplete, core.PassFailed, core.PassPartial} {
		_, ok := series(t, rig.reg, "devicechain_automation_intent_plan_prune_passes_total", map[string]string{"outcome": outcome})
		require.True(t, ok, "the %s pass series exists before any pass has run", outcome)
	}
	require.Equal(t, ids, planIDs(t, rig), "premise: nothing is deleted before the task starts")

	require.NoError(t, p.Start(context.Background()))
	t.Cleanup(func() { stopPruner(t, p) })
	require.Eventually(t, func() bool {
		v, _ := series(t, rig.reg, "devicechain_automation_intent_plans_pruned_total", nil)
		return v == 2
	}, 20*time.Second, 5*time.Millisecond, "the task prunes the two plans past retention that nothing rests on")
	require.Equal(t, []int64{ids[0], ids[3]}, planIDs(t, rig), "the plan at last_plan_id and the newest are kept")
	require.Eventually(t, func() bool {
		v, _ := series(t, rig.reg, "devicechain_automation_intent_plan_prune_passes_total", map[string]string{"outcome": core.PassComplete})
		return v >= 3
	}, 20*time.Second, 5*time.Millisecond)
	v, _ := series(t, rig.reg, "devicechain_automation_intent_plans_pruned_total", nil)
	require.Equal(t, 2.0, v, "later passes find nothing more")
	require.Equal(t, []int64{ids[0], ids[3]}, planIDs(t, rig))
}

// The pod's prune task runs hourly, under the task name the generic stalled-task alert reads, and
// cannot be built without the store.
func TestThePodsPlanPruneRunsAtTheBuildsInterval(t *testing.T) {
	rig := newReconcilerRig(t)
	p, err := newIntentPruner(rig.ms, rig.store)
	require.NoError(t, err)
	require.NoError(t, p.Start(context.Background()))
	t.Cleanup(func() { stopPruner(t, p) })
	interval, ok := series(t, rig.reg, "devicechain_automation_intent_plan_prune_pass_interval_seconds", nil)
	require.True(t, ok)
	require.Equal(t, 3600.0, interval)
	require.Equal(t, time.Hour, model.PruneInterval)

	_, err = newIntentPruner(rig.ms, nil)
	require.Error(t, err, "no store")
}

// The serving lifecycle refuses to start a pod whose initialization built no prune task, and
// stops and terminates one that has none without complaint.
func TestTheLifecycleRunsThePlanPrune(t *testing.T) {
	saved, savedSvc, savedBoundary, savedReconciler, savedPruner := Microservice, Svc, Boundary, Reconciler, Pruner
	savedCounts := configurationCountsRefresh
	t.Cleanup(func() {
		Microservice, Svc, Boundary, Reconciler, Pruner = saved, savedSvc, savedBoundary, savedReconciler, savedPruner
		configurationCountsRefresh = savedCounts
	})
	cb := lifecycleCallbacks()

	// A pod with a reconciler and no prune task does not start.
	bare := newReconcilerRig(t)
	Svc = service.FromManagers(bare.ms, service.Managers{})
	r, err := buildIntentReconciler(bare.ms, bare.store, bare.device, func() bool { return false }, testInterval)
	require.NoError(t, err)
	Reconciler, Pruner, configurationCountsRefresh = r, nil, nil
	require.ErrorIs(t, cb.Starter.Postprocess(context.Background()), errNoPruner)
	require.NoError(t, cb.Stopper.Preprocess(context.Background()), "stopping a pod with no prune task is a no-op")
	require.NoError(t, cb.Terminator.Preprocess(context.Background()))

	rig := newReconcilerRig(t)
	ids := plantedPlans(t, rig)
	Svc = service.FromManagers(rig.ms, service.Managers{})
	r, err = buildIntentReconciler(rig.ms, rig.store, rig.device, func() bool { return false }, testInterval)
	require.NoError(t, err)
	p, err := buildIntentPruner(rig.ms, rig.store, testInterval, model.PruneLimits{})
	require.NoError(t, err)
	Reconciler, Pruner = r, p
	testConfigurationCountRefresh(t, rig)
	require.NoError(t, cb.Starter.Postprocess(context.Background()))
	require.Eventually(t, func() bool { return len(planIDs(t, rig)) == 2 }, 20*time.Second, 5*time.Millisecond, "the Starter runs the prune")
	require.Equal(t, []int64{ids[0], ids[3]}, planIDs(t, rig))
	require.NoError(t, cb.Stopper.Preprocess(context.Background()))
	passes := func() float64 {
		v, _ := series(t, rig.reg, "devicechain_automation_intent_plan_prune_passes_total", map[string]string{"outcome": core.PassComplete})
		return v
	}
	stopped := passes()
	time.Sleep(10 * testInterval)
	require.Equal(t, stopped, passes(), "the Stopper stops the prune")
	require.NoError(t, cb.Terminator.Preprocess(context.Background()))
}
