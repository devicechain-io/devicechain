// Copyright The DeviceChain Authors
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"context"
	"strconv"
	"time"

	"github.com/devicechain-io/dc-microservice/control"
	"github.com/devicechain-io/dc-microservice/controljournal"
	"github.com/devicechain-io/dc-microservice/core"
	"github.com/devicechain-io/dc-microservice/rdb"
)

type enqueueControlReceipt struct {
	incarnation *rdb.TenantIncarnation
	captured    time.Time
	effect      ControlEffect
	devices     map[string]enqueueDecision
}

type enqueueDecision struct {
	decision control.Decision
	duration time.Duration
}

func (api *Api) controlEnqueueReceipt(effect ControlEffect) *enqueueControlReceipt {
	if api.ControlJournal == nil {
		return nil
	}
	return &enqueueControlReceipt{captured: time.Now(), effect: effect, devices: make(map[string]enqueueDecision)}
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
	row := r.row(tenant, token, device, point)
	row.Action = api.ControlJournal.Boundary(row.Stage, row.Decision)
	api.ControlJournal.Try(row)
}

func (r *enqueueControlReceipt) row(tenant, token, device, point string) controljournal.Row {
	got, ok := r.devices[device]
	if !ok {
		got.decision = control.UnknownDecision(control.ReasonClaimStoreUnavailable)
	}
	var incarnation rdb.TenantIncarnation
	if r.incarnation != nil {
		incarnation = *r.incarnation
	}
	return controljournal.Row{
		Incarnation: incarnation, TenantId: tenant, Stage: controljournal.StageCommandEnqueue, EffectID: token,
		Point: point, Device: device, Class: r.effect.Class, Kind: r.effect.Kind, Writer: r.effect.Writer,
		Decision: got.decision, Duration: got.duration, Baseline: controljournal.BaselineCommitted, CapturedAt: r.captured,
	}
}

// journalBatchEnqueue hands off the batch's existing immutable device list and
// evidence. Receipt expansion and token formatting run on the audit worker.
func (api *Api) journalBatchEnqueue(ctx context.Context, r *enqueueControlReceipt, id uint, point string, devices []string) {
	defer creditCampaignEvidence(ctx)()
	if r == nil {
		return
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return
	}
	action := api.ControlJournal.Boundary(controljournal.StageCommandEnqueue, control.UnknownDecision(control.ReasonBudgetExhausted))
	work := func(_ context.Context, emit func(controljournal.Row)) {
		for i, device := range devices {
			row := r.row(tenant, batchCommandToken(id, i), device, point)
			row.Action = action
			emit(row)
		}
	}
	api.ControlJournal.TryWork(controljournal.StageCommandEnqueue, len(devices), work)
}

func (api *Api) journalCampaignFiring(ctx context.Context, members []CampaignElement, point string,
	r *enqueueControlReceipt, accepted map[string]string, refusals map[string]string, fallback string) {
	defer creditCampaignEvidence(ctx)()
	j := api.ControlJournal
	if j == nil {
		return
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return
	}
	captured := time.Now()
	stage := controljournal.StageCampaignFiring
	action := j.Boundary(stage, control.UnknownDecision(control.ReasonUnresolvedScope))
	j.TryWork(stage, len(members), func(_ context.Context, emit func(controljournal.Row)) {
		for _, m := range members {
			id := strconv.FormatUint(uint64(m.ID), 10)
			row := controljournal.Row{TenantId: tenant, EffectID: id, Device: m.DeviceToken, Point: point,
				Class: control.ClassSchedule, Kind: control.KindBulk, Writer: "service:command-delivery",
				CapturedAt: captured, Decision: control.UnknownDecision(control.ReasonUnresolvedScope)}
			if r != nil {
				row = r.row(tenant, id, m.DeviceToken, point)
			}
			row.Stage, row.Action = stage, action
			if m.ClaimedAt.Valid {
				row.Attempt = m.ClaimedAt.Time.UnixNano()
			}
			if token, ok := accepted[m.DeviceToken]; ok {
				row.Baseline, row.RelatedEffectID = string(ElementDispatched), token
			} else {
				row.Baseline, row.BaselineReason = string(ElementRefused), refusals[m.DeviceToken]
				if row.BaselineReason == "" {
					row.BaselineReason = fallback
				}
			}
			emit(row)
		}
	})
}
