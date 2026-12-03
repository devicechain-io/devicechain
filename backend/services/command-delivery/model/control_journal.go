// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
)

type enqueueControlReceipt struct {
	effect  ControlEffect
	devices map[string]enqueueDecision
}

type enqueueDecision struct {
	decision control.Decision
	duration time.Duration
}

func (api *Api) controlEnqueueReceipt(effect ControlEffect) *enqueueControlReceipt {
	if api.ControlJournal == nil {
		return nil
	}
	return &enqueueControlReceipt{effect: effect, devices: make(map[string]enqueueDecision)}
}

func (r *enqueueControlReceipt) record(device string, decision control.Decision, legacy ControlEvidence, duration time.Duration) {
	if r == nil {
		return
	}
	if decision.Result == "" {
		var verdict control.Verdict
		if legacy.recordable() {
			switch legacy.WouldRefuse {
			case control.CodeControlHold, control.CodeControlClaim:
				verdict = control.Verdict{Outcome: control.OutcomeWouldRefuse, Code: legacy.WouldRefuse}
			default:
				verdict.Outcome = control.Outcome(legacy.WouldRefuse)
			}
		}
		decision = control.DecisionFromVerdict(verdict)
		if legacy.recordable() {
			decision.Generation, decision.GenerationFrom = &legacy.Generation, control.GenerationSnapshot
		}
	}
	r.devices[device] = enqueueDecision{decision: decision, duration: duration}
}

func (r *enqueueControlReceipt) unknown(devices []string, decision control.Decision, duration time.Duration) {
	if r == nil {
		return
	}
	for _, device := range devices {
		r.record(device, decision, ControlEvidence{}, duration)
	}
}

func (r *enqueueControlReceipt) cacheHit(devices []string) {
	zero := int64(0)
	r.unknown(devices, control.Decision{
		Result: control.OutcomeAdmitted, Reason: control.ReasonNone, Generation: &zero, GenerationFrom: control.GenerationEnqueueCache,
	}, 0)
}

func (api *Api) journalCommandEnqueue(ctx context.Context, r *enqueueControlReceipt, token, device, point string) {
	if r == nil {
		return
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok || tenant == "" {
		return
	}
	got, ok := r.devices[device]
	if !ok {
		got.decision = control.UnknownDecision(control.ReasonClaimStoreUnavailable)
	}
	api.ControlJournal.Try(controljournal.Row{
		TenantId: tenant, Stage: controljournal.StageCommandEnqueue, EffectID: token,
		Point: point, Device: device, Class: r.effect.Class, Kind: r.effect.Kind, Writer: r.effect.Writer,
		Decision: got.decision, Duration: got.duration, Baseline: controljournal.BaselineCommitted,
	})
}
