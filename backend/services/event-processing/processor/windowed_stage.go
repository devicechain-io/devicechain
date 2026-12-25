// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package processor

import (
	"time"

	"github.com/devicechain-io/dc-event-processing/internal/geofence"
	"github.com/devicechain-io/dc-event-processing/internal/runtime"
)

// newStage builds the empty stage and output that go with a new engine.
func (rp *ResolvedEventsProcessor) newStage() {
	rp.stage = runtime.NewStage(rp.registry, rp.cfg.Lateness, rp.metrics.recordWindowedMetric)
	rp.output = newWindowedOutput(rp.cfg.ResolvedWriter, func(n int) { rp.metrics.recordWindowedDropped(droppedOutput, n) })
}

// installRule gives the engine a rule the registry has just admitted. The windowed metrics of a
// profile version are filed there too and are the stage's.
func (rp *ResolvedEventsProcessor) installRule(sr runtime.ScopedRule) {
	if sr.Windowed == nil {
		rp.engine.UpsertRule(sr.Compiled.Core)
	}
}

// removeRuleState drops what the engine or the stage holds under an id. Values already computed
// are still stored.
func (rp *ResolvedEventsProcessor) removeRuleState(id string) {
	rp.engine.RemoveRule(id)
	rp.stage.RemoveMatching(func(rule string) bool { return rule == id })
}

// applyFinal takes in the readings whose windows have become final: their values go to the output,
// and the rules that waited are evaluated. The engine is given each reading at the frontier it
// stands at, so the reading precedes every timer, pane and hold the caller's next step will close.
// It reports whether the engine was given any, which records seq in it.
func (rp *ResolvedEventsProcessor) applyFinal(seq uint64, final []runtime.Final, trigger time.Time, replayable bool) bool {
	fed := false
	for _, f := range final {
		if f.Output != nil {
			rp.output.add(*f.Output)
		}
		if !f.RulesWait {
			continue
		}
		ev := f.Reading
		var attr map[string]float64
		if rp.attrView != nil {
			attr = rp.attrView.For(f.Tenant, ev.SourceDeviceToken)
		}
		var fences *geofence.FenceSet
		if rp.fenceView != nil {
			fences = rp.fenceView.ForEvent(f.Tenant, ev)
		}
		plan := rp.registry.PlanFinal(seq, f, attr, fences)
		rp.metrics.RecordFanout(len(plan.Events), plan.EvalErrors)
		for _, d := range plan.Descopes {
			rp.tagNext(trigger, replayable)
			rp.engine.Descope(d.RuleID, d.Series, d.At)
		}
		if len(plan.Events) > 0 {
			rp.tagNext(trigger, replayable)
			// The zero time moves no frontier: the caller's own step does that next.
			rp.engine.ProcessReceivedMember(seq, time.Time{}, f.Receipt, plan.Events)
			fed = true
		}
	}
	return fed
}
