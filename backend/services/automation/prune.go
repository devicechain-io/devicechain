// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/devicechain-io/dc-automation/model"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/prometheus/client_golang/prometheus"
)

// This file runs the plan prune on a serving pod: the periodic task that calls model.Pruner.Pass
// and the counter of the rows it deleted. What is pruned, and what never is, is model/prune.go.
//
// 🔴 NOTHING HERE IS CONFIGURED, for the reason reconcile.go gives: the interval, the retention and
// the batch size are constants of the build, so a rolling upgrade needs no new configuration key.
// The task needs no leader either. Every replica runs it; two replicas pruning one intent delete
// the same rows, and the second finds them gone.

// prunerTask is the task's lifecycle name: the component is "automation-intent-plan-prune". Its
// pass metrics are named by the literal "intent_plan_prune" where the task is built
// (devicechain_automation_intent_plan_prune_passes_total and its neighbours), which is the task
// label the generic PeriodicTaskStalled alert reports it under.
const prunerTask = "intent-plan-prune"

// Pruner is the plan prune on this pod.
var Pruner *intentPruner

// intentPruner is the prune pass, the periodic task that runs it, and the counter of what it
// deleted.
type intentPruner struct {
	pruner *model.Pruner
	task   *core.PeriodicTask
	// reaper marks agent proposals nobody decided in time EXPIRED, over the same store.
	reaper *core.PeriodicTask
	// pruned is devicechain_automation_intent_plans_pruned_total. It is a plain counter, so its
	// one series exists at zero from the moment it is registered, before any pass has run.
	pruned prometheus.Counter
}

// newIntentPruner builds the prune pass over the served intent store and initializes its task, at
// the build's interval.
func newIntentPruner(ms *core.Microservice, store *model.Api) (*intentPruner, error) {
	return buildIntentPruner(ms, store, model.PruneInterval, model.PruneLimits{})
}

// buildIntentPruner is newIntentPruner at a given interval and retention rule, which only a test
// chooses. The task is initialized under its own context, so only stop ends it.
func buildIntentPruner(ms *core.Microservice, store *model.Api, interval time.Duration, limits model.PruneLimits) (*intentPruner, error) {
	if store == nil {
		return nil, errors.New("automation: the plan prune needs the intent store")
	}
	p := &intentPruner{
		pruner: &model.Pruner{API: store, Limits: limits},
		pruned: ms.NewCounter("intent_plans_pruned_total",
			"Recorded intent plans deleted by the prune pass: those beyond an intent's newest 5,000, or older than 90 days. "+
				"The plan an intent's status rests on is never deleted."),
	}
	p.pruner.Report = func(deleted int64) { p.pruned.Add(float64(deleted)) }
	p.task = core.NewPeriodicTask(area, prunerTask, interval, p.pruner.Pass,
		core.NewNoOpLifecycleCallbacks(), ms.NewPeriodicTaskMetrics("intent_plan_prune"))
	if err := p.task.Initialize(context.Background()); err != nil {
		return nil, fmt.Errorf("automation: initializing the plan prune: %w", err)
	}
	p.reaper = core.NewPeriodicTask(area, "agent-proposal-reaper", time.Minute, store.ExpireAgentProposals,
		core.NewNoOpLifecycleCallbacks(), ms.NewPeriodicTaskMetrics("agent_proposal_reaper"))
	if err := p.reaper.Initialize(context.Background()); err != nil {
		return nil, fmt.Errorf("automation: initializing the agent proposal reaper: %w", err)
	}
	return p, nil
}

// errNoPruner refuses to start a pod whose initialization built no prune pass. Such a pod would
// record plans and never delete one, which nothing else would show until the table was large.
var errNoPruner = errors.New("automation: the plan prune was not built; the area does not serve without it")

// Start begins the passes, after the managers have started.
func (p *intentPruner) Start(ctx context.Context) error {
	if p == nil {
		return errNoPruner
	}
	if err := p.task.Start(ctx); err != nil {
		return err
	}
	return p.reaper.Start(ctx)
}

// Stop ends the passes. It runs before the managers stop: the task's stop cancels the pass in
// flight and waits for it, so no delete is still running when the relational manager stops.
// Stopping a nil pruner is a no-op.
func (p *intentPruner) Stop(ctx context.Context) error {
	if p == nil {
		return nil
	}
	return errors.Join(p.task.Stop(ctx), p.reaper.Stop(ctx))
}

// terminate releases the task.
func (p *intentPruner) terminate(ctx context.Context) error {
	if p == nil {
		return nil
	}
	return errors.Join(p.task.Terminate(ctx), p.reaper.Terminate(ctx))
}
