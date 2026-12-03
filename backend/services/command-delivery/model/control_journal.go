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
	placement   rdb.EvidencePlacement
	captured    time.Time
	effect      ControlEffect
	devices     map[string]enqueueDecision
}

// controlBoundary observes the raw adapter output before handing the row to the journal.
func (api *Api) controlBoundary(stage controljournal.Stage, decision control.Decision) control.Action {
	adapter := api.controlBoundaryAdapter
	if adapter == nil {
		return api.ControlJournal.Boundary(stage, decision)
	}
	action := adapter(control.ModeShadow, decision)
	api.ControlJournal.RecordBoundaryAction(stage, action)
	return action
}

type enqueueDecision struct {
	decision control.Decision
	duration time.Duration
}

func (api *Api) controlEnqueueReceipt(ctx context.Context, effect ControlEffect) *enqueueControlReceipt {
	if api.ControlJournal == nil {
		return nil
	}
	return &enqueueControlReceipt{captured: time.Now(), placement: api.RDB.EvidencePlacementOf(ctx),
		effect: effect, devices: make(map[string]enqueueDecision)}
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
	row.Action = api.controlBoundary(row.Stage, row.Decision)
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
		Incarnation: incarnation, Placement: r.placement, TenantId: tenant, Stage: controljournal.StageCommandEnqueue, EffectID: token,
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
	work := func(_ context.Context, emit func(controljournal.Row)) {
		for i, device := range devices {
			row := r.row(tenant, batchCommandToken(id, i), device, point)
			row.Action = api.controlBoundary(row.Stage, row.Decision)
			emit(row)
		}
	}
	api.ControlJournal.TryWork(controljournal.StageCommandEnqueue, len(devices), work)
}

type campaignCaptureKey struct{}

func (api *Api) captureCampaignFiring(ctx context.Context) context.Context {
	if api.ControlJournal == nil || ctx.Value(campaignCaptureKey{}) != nil {
		return ctx
	}
	return context.WithValue(ctx, campaignCaptureKey{}, api.controlEnqueueReceipt(ctx,
		ControlEffect{Class: control.ClassSchedule, Kind: control.KindBulk, Writer: api.ServiceWriter}))
}

func (api *Api) journalCampaignFiring(ctx context.Context, members []CampaignElement, point string,
	receipt *enqueueControlReceipt, recovered map[string]Command, status CampaignElementStatus, reason string,
	incarnation rdb.TenantIncarnation) {
	defer creditCampaignEvidence(ctx)()
	j := api.ControlJournal
	if j == nil {
		return
	}
	tenant, ok := core.TenantFromContext(ctx)
	if !ok {
		return
	}
	capture, _ := ctx.Value(campaignCaptureKey{}).(*enqueueControlReceipt)
	stage := controljournal.StageCampaignFiring
	j.TryWork(stage, len(members), func(_ context.Context, emit func(controljournal.Row)) {
		for _, m := range members {
			id := strconv.FormatUint(uint64(m.ID), 10)
			cmd := recovered[m.DeviceToken]
			row := capture.row(tenant, id, m.DeviceToken, point)
			row.Incarnation = incarnation
			if receipt != nil {
				row = receipt.row(tenant, id, m.DeviceToken, point)
				if !row.Incarnation.Known {
					row.Incarnation = incarnation
				}
			} else {
				row.Decision = recoveredEnqueueDecision(cmd)
				if cmd.Token != "" {
					row.Writer = dispatchControlEffect(cmd).Writer
				}
			}
			row.Stage = stage
			row.Action = api.controlBoundary(stage, row.Decision)
			if m.ClaimedAt.Valid {
				row.Attempt = m.ClaimedAt.Time.UnixNano()
			}
			row.Baseline, row.BaselineReason, row.RelatedEffectID = string(status), reason, cmd.Token
			emit(row)
		}
	})
}

func recoveredEnqueueDecision(cmd Command) control.Decision {
	if !cmd.ControlWouldRefuse.Valid || !cmd.ControlGeneration.Valid {
		return control.Decision{Result: control.OutcomeNoEvidence, Reason: control.ReasonNone}
	}
	var receipt enqueueControlReceipt
	receipt.devices = make(map[string]enqueueDecision, 1)
	receipt.record(cmd.DeviceToken, control.Decision{}, ControlEvidence{
		WouldRefuse: cmd.ControlWouldRefuse.String, Generation: cmd.ControlGeneration.Int64,
	}, 0)
	decision := receipt.devices[cmd.DeviceToken].decision
	if decision.Generation != nil {
		decision.GenerationFrom = control.GenerationEnqueueStamp
	}
	return decision
}
